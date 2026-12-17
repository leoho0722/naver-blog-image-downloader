# Backend 開發指引

> API 介面、環境變數與 CI/CD 摘要請參閱 [README.md](README.md)。
> 基礎設施與部署（CloudFormation 模板、參數檔、回復程序、發版檢查清單）請參閱 monorepo root 的 [infra/README.md](../../infra/README.md)。
> 共用規範（正體中文註解、Conventional Commits、版號管理、Spectra SDD）請參閱 monorepo root [CLAUDE.md](../../CLAUDE.md)。

## 專案概述

Naver Blog 工具 API，部署於 AWS Lambda（容器映像模式）。透過模組化路由架構提供 API 端點：`POST /api/photos`（照片函式，擷取與打包的 action）與三條資源路由 `GET /api/jobs/{job_id}`（任務服務）、`POST /api/packages`、`GET /api/packages/{package_id}`（打包服務）。三條資源路由是 `POST /api/photos` 的 `status`、`package`、`package_status` 的對應新路由，後端 2.3.0 與平台 1.3.0 已於 2026-12-16 依序上線，見「部署」。

## 程式結構

所有原始碼位於 `src/`，測試檔案位於 `tests/`。

同一個容器映像部署成三支 Lambda 函式，用不同的入口：照片函式（原函式，入口 `app.lambda_handler`，也是映像預設的 `CMD`）處理 `POST /api/photos` 與擷取 worker；打包服務函式（`<stack 名稱>-python-packager`，入口 `packager_app.lambda_handler`）處理打包（照片函式的同步呼叫、背景 worker，以及 API Gateway 的 `POST /api/packages` 與 `GET /api/packages/{package_id}`）；任務服務函式（`<stack 名稱>-python-jobs`，入口 `job_service_app.lambda_handler`）替其他函式讀取任務，回應打包服務的同步呼叫，也回應 API Gateway 的 `GET /api/jobs/{job_id}`。三支函式各有自己的執行角色、日誌群組與 `/tmp`，定義在 `infra/photo-resources.yaml`。

三條資源路由由哪支函式回應（回應的狀態碼與內容和對應的舊 action 相同）：

| 路由 | 回應的函式 | 對應的舊 action |
| --- | --- | --- |
| `GET /api/jobs/{job_id}` | 任務服務（`job_service_app.lambda_handler`，`<stack 名稱>-python-jobs`） | `POST /api/photos` 的 `status` |
| `POST /api/packages`（請求內容 `{"job_id": ..., "indices": [...]}`，`indices` 可省略） | 打包服務（`packager_app.lambda_handler`，`<stack 名稱>-python-packager`） | `package` |
| `GET /api/packages/{package_id}` | 打包服務 | `package_status` |

- 缺少識別碼回 400「缺少 job_id 參數」或「缺少 package_id 參數」；`POST /api/packages` 的請求內容用與照片函式相同的嚴格檢查（`request_body.read_request_body`），不合格回 400「請求內容格式錯誤，請檢查輸入後再試一次。」，不讀寫 S3、不呼叫任何 Lambda。
- 兩條 GET 路由的每個回應（含 400 與錯誤回應）都帶 `Cache-Control: no-store`，進度與下載連結不會被瀏覽器或中間的快取重用（`routeKey` 對不上、不屬於任何一條路由的 404 除外）；`POST /api/packages` 與 `POST /api/photos` 不帶。
- `POST /api/photos` 不變，舊 action 照常可用；Web 1.9.0 起使用這三條新路由，舊 action 只剩 1.8.2 以前的舊頁面使用，到 #69 下架。

### 路由層

- `src/app.py` — 照片函式（原函式）的入口 `lambda_handler`：每次呼叫一開始先以 `helper.clear_logs()` 清空 log list（`helper.get_logs()` 取得的紀錄清單），worker 開始時也會清空，所以寫進 S3 的 log 檔只有這次 worker 執行的紀錄；接著，含 `_async_worker` 的事件以 `workers.dispatch(event, WORKER_TYPES, context)` 交給 worker（並把這次呼叫的 Lambda context 一起交給它，擷取 worker 用它算完成期限），其餘先以 `router.find_handler` 依 API Gateway v2 的 `rawPath` 與 method 查路由，找到才以 `request_body.read_request_body` 嚴格解析並檢查請求內容，再呼叫 handler（見下方「路由分派流程」）。照片函式的路由方式不變（`rawPath` + `router.find_handler`，以 `@route` 登記）；路由模組由 `app.py` 明確匯入（目前是 `routes.photos`，匯入時觸發 `@route` 登記），因為 `routes/__init__.py` 不匯入任何子模組，漏掉匯入，`POST /api/photos` 就查不到路由而回 404。`WORKER_TYPES` 是這個入口負責的 worker 類型集合，目前是 `{"photos"}`。明確匯入 `extraction.naver`，觸發擷取 worker 的註冊；漏掉匯入，或類型不在 `WORKER_TYPES` 裡，背景事件都會被忽略，並印出 `worker_event_ignored` 紀錄（`WORKER_TYPES` 裡有、卻沒匯入的，`reason` 是 `not_registered`；類型不在 `WORKER_TYPES` 裡的，`reason` 是 `not_accepted`）。不匯入 `packager.worker`：打包 worker 只在打包服務函式執行，照片函式收到 `_worker_type` 是 `package` 的 worker 事件時直接忽略（不寫 S3、不呼叫函式、不拋錯），同樣印出 `worker_event_ignored` 紀錄（`reason` 是 `not_accepted`），不論同一個行程裡有沒有別的 worker 模組註冊了它
- `src/packager_app.py` — 打包服務函式的入口 `lambda_handler`：與照片函式同一個映像，由模板的 `ImageConfig.Command: ["packager_app.lambda_handler"]` 換入口（Dockerfile 的 `ENTRYPOINT` 與 `CMD` 不變）。每次呼叫一開始先以 `helper.clear_logs()` 清空 log list，打包 worker 開始時也會清空，所以寫進 S3 的打包 log 只有這次 worker 執行的紀錄；接著，含 `_async_worker` 的事件以 `workers.dispatch(event, {"package"}, context)` 交給 worker（連同這次呼叫的 Lambda context），只執行 `package`，其他類型（包括沒帶 `_worker_type`、被當成 `photos` 的事件）一律忽略，並印出 `worker_event_ignored` 紀錄；接著，API Gateway 送來的 HTTP 事件（`router.is_http_api_event(event)` 為真，也就是事件的 `requestContext.http` 是物件）交給 `routes.packages.handle_http_event`，由它回 `POST /api/packages` 與 `GET /api/packages/{package_id}`；其餘事件交給 `packager.api.handle_request`（內部 API，見下方「打包服務」）。`routes.packages` 在同一個行程直接呼叫 `packager.api.handle_request`，內部請求與 `packager.client` 從照片函式送出的相同，所以新舊兩條路徑的驗證順序、錯誤代號與 `unavailable`（任務服務被節流）都一樣。帶 `_async_worker` 的事件一律先當成 worker 事件，不會被當成 HTTP 事件；HTTP 事件也不會被當成內部請求。只匯入打包需要的模組，不匯入 `extraction` 與 Playwright，也不匯入 `jobs.service` 與 `jobs.repository`（任務改經 `jobs.client` 向任務服務函式取得），路由模組只匯入 `routes.packages`（連帶載入 `routes.package_responses`），不匯入 `routes.photos`、`routes.jobs`、`routes.job_responses`，由邊界測試看守（見「模組依賴方向」）
- `src/job_service_app.py` — 任務服務函式的入口 `lambda_handler`：與照片函式同一個映像，由模板的 `ImageConfig.Command: ["job_service_app.lambda_handler"]` 換入口。每次呼叫一開始先以 `helper.clear_logs()` 清空 log list，所有事件都經過這一步；接著分辨兩種事件：API Gateway 送來的 HTTP 事件（`router.is_http_api_event(event)` 為真，也就是事件的 `requestContext.http` 是物件）交給 `routes.jobs.handle_http_event`，由它回 `GET /api/jobs/{job_id}`；其他事件照舊交給 `jobs.api.handle_request`（內部 API，見下方「任務服務 `jobs/`」，請求長得像 `{"op": <操作名稱>, ...}`，目前有八個操作：`get`、`get_packageable`、`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`），回傳它的結果；其中 `complete` 與 `fail` 以非同步呼叫（`Event`）送來，呼叫端收不到回傳值，走的仍是同一條內部請求的路徑。HTTP 事件不會被當成內部請求。沒有背景 worker，也不用 `@route` 查路由：帶 `_async_worker` 的事件沒有 `op`，和其他無法辨識的事件一樣回 `bad_request`。只匯入任務需要的模組，不匯入 `extraction`、Playwright 與 `packager`，路由模組只匯入 `routes.jobs`（連帶載入 `routes.job_responses`），不匯入 `routes.photos`、`routes.packages`、`routes.package_responses`，由邊界測試看守（見「模組依賴方向」）
- `src/router.py` — 輕量級路由器（`@route` 裝飾器、`find_handler()`（只查找 handler、不執行，執行由 `app.py` 負責）、`extract_route_info()`），以及服務入口用的兩個函式：`is_http_api_event(event)`（事件是 dict、`requestContext` 是 dict、其中的 `http` 也是 dict 才為真；任何型別的事件都不拋例外，內部請求與 worker 事件都回假）與 `path_parameter(event, name)`（從事件的 `pathParameters` 取路徑參數，只接受非空字串，其他情況一律回 `None`，不拋例外）
- `src/request_body.py` — 請求內容的嚴格檢查：`read_request_body(event)` 讀出 API Gateway 事件的 `body`，格式不合法時回傳 `None`（規則見下方「路由分派流程」第 5 步），`MALFORMED_BODY_MESSAGE` 是不合法時回 400 的固定訊息。原本寫在 `app.py`，現在照片函式與打包服務的 `POST /api/packages` 共用同一份；只匯入標準函式庫與 `helper`
- `src/routes/` — 路由模組套件，只負責請求解析、必填欄位驗證、action 分派與 HTTP 回應。HTTP 狀態碼與回應形狀只在這個套件決定（`jobs/`、`packager/`、`storage/` 這些規則層與儲存層不碰 HTTP）
  - `__init__.py` — 不匯入任何子模組。各入口自己匯入需要的路由模組，每個入口只載入自己的路由，不會連帶載入別的入口才用得到的東西
  - `jobs.py` — `GET /api/jobs/{job_id}`，只由任務服務載入。`handle_http_event(event, context)` 以事件的 `routeKey`（例如 `GET /api/jobs/{job_id}`）查模組內的 `_ROUTES` 對照表，找到處理函式就呼叫；識別碼由 `router.path_parameter(event, "job_id")` 取得，缺少回 400「缺少 job_id 參數」；不讀請求內容。每個回應（含 400 與錯誤回應）都帶 `Cache-Control: no-store`
  - `job_responses.py` — 任務進度的回應對照：`job_status_response(job_id, *, extra_headers=None)` 查任務（`jobs.service.get`）並轉成 HTTP 回應（200、404、500 `failed`、503 逾期收斂持續競爭、500 AI 任務資料格式錯誤），新舊兩條路由共用它，所以對同一個任務一定回一樣的狀態碼與內容；照片函式與任務服務載入它（它會匯入 `jobs.service`）
  - `packages.py` — `POST /api/packages` 與 `GET /api/packages/{package_id}`，只由打包服務載入，`routeKey` 對照表的做法與 `routes/jobs.py` 相同。`POST /api/packages` 先以 `request_body.read_request_body` 檢查請求內容，再檢查 `job_id`（缺少、空字串或不是字串回 400「缺少 job_id 參數」），兩種 400 都不讀寫 S3、不呼叫任何 Lambda；`indices` 原樣交給打包規則驗證，不自己驗證；回應不帶 `Cache-Control`。`GET /api/packages/{package_id}` 從路徑參數取識別碼（缺少回 400「缺少 package_id 參數」），不讀請求內容，每個回應都帶 `Cache-Control: no-store`。兩條路由都把請求整理成內部請求，在同一個行程直接呼叫 `packager.api.handle_request`，結果交給 `routes.package_responses` 轉成回應
  - `package_responses.py` — 打包內部 API 結果的回應對照：`PACKAGE_ERROR_STATUS_CODES`（錯誤代號對應的狀態碼，鍵是 `PackagerErrorCode` 的成員）、`request_package_response(result)`、`package_status_response(result, *, extra_headers=None)`，新舊路由共用；照片函式與打包服務載入它（只匯入 `response_builder`、`data_models` 與 `workers`，不匯入 `packager`、`jobs` 底下的模組）
  - 服務路由（`routes/jobs.py`、`routes/packages.py`）收到 `routeKey` 不是字串或不在對照表裡的事件：回 404 `{"error": "未知的路徑: <path>"}`（`path` 是去掉 stage 前綴的請求路徑，與照片函式相同），並以 `helper.log_event` 印出一行 `{"event": "http_route_unknown", "route_key": <事件的 routeKey>}`，不呼叫任務規則或內部 API、不讀任何 S3 物件，這個 404 不帶 `Cache-Control`。API Gateway 只會把模板設定的路由送進來，所以出現這筆紀錄代表模板與程式的路由名稱對不上；4xx 不進錯誤監控，這筆紀錄是唯一的線索，可用 CloudWatch Logs Insights 以 `event = "http_route_unknown"` 查詢（任務服務與打包服務各寫在自己的日誌群組）
  - `photos.py` — `/api/photos`（POST）：依 action 分派，並驗證各 action 的必填欄位（`job_id`、`package_id`：打包的兩個識別碼缺少、空字串或不是字串都回 400）；`download` 的 `blog_url` 由 `_handle_submit` 先經 `blog_url.normalize_blog_url` 檢查：沒帶、`null` 或空字串回 400「缺少 blog_url 參數」；不合格（不是字串、只有空白，或不是單篇 Naver 部落格文章的網址，包含主機正確、但不是單篇文章的網址，例如部落格首頁）回 400 固定訊息（`BLOG_URL_REJECTED_MESSAGE`，「請貼上單篇 Naver 部落格文章的網址。」，和 Go 的 `invalidArticleURLMessage` 是同一句）。兩種都在建立任務之前就回傳，不寫 S3、不派送 worker；合格時任務與 worker 事件存的都是 `normalize_blog_url` 回傳的正規網址（`https://blog.naver.com/<部落格 ID>/<文章編號>`，一律是桌面版主機），使用者送來的其他寫法（手機版、前後空白、查詢參數、片段等）都不會被保存。任務規則交給 `jobs.service`；`status` 檢查完 `job_id` 之後交給 `routes/job_responses.py` 的 `job_status_response` 轉成回應。打包規則不在照片函式執行：`package` 與 `package_status` 經 `packager.client` 同步呼叫打包服務，再交給 `routes/package_responses.py` 把結果轉成 HTTP 回應（錯誤代號對應的狀態碼集中在那裡的 `PACKAGE_ERROR_STATUS_CODES`（鍵是 `PackagerErrorCode` 的成員），其中 `unavailable` 對應 503，訊息與打包服務本身被節流時相同；被節流時的 503 與識別碼檢查留在 `routes/photos.py`），不匯入 `packager.service`。`POST /api/photos` 所有 action 的狀態碼與回應內容和新增資源路由之前逐字相同
  - 各入口載入的路由模組（`tests/test_architecture_boundaries.py` 以允許清單看守，新增的路由模組預設不會被任何入口載入）：

    | 模組 | 內容 | 載入它的入口 |
    | --- | --- | --- |
    | `routes.photos` | `POST /api/photos` | 照片函式 |
    | `routes.jobs` | `GET /api/jobs/{job_id}` | 任務服務 |
    | `routes.job_responses` | 任務進度的回應對照（`job_status_response`） | 照片函式、任務服務 |
    | `routes.packages` | `POST /api/packages`、`GET /api/packages/{package_id}` | 打包服務 |
    | `routes.package_responses` | 打包內部 API 結果的回應對照（`PACKAGE_ERROR_STATUS_CODES`、`request_package_response`、`package_status_response`） | 照片函式、打包服務 |

    三個入口允許載入的 `routes` 底下的模組：照片函式 `routes`、`routes.photos`、`routes.job_responses`、`routes.package_responses`；任務服務 `routes`、`routes.jobs`、`routes.job_responses`；打包服務 `routes`、`routes.packages`、`routes.package_responses`（`routes` 是套件本身，載入子模組時一併載入）

### 背景 worker

- `src/workers.py` — 背景 worker 的註冊、分派、非同步自呼叫與同步呼叫
  - `worker(worker_type)`：裝飾器，把函式註冊為指定類型的 worker；同一類型重複註冊會拋出 `ValueError`
  - `dispatch(event, worker_types, context)`：依 `_worker_type` 找到註冊的函式執行，但只執行 `worker_types`（這個入口負責的類型集合）裡的類型；執行 worker 時以 `handler(event, context)` 呼叫，`context` 必填（漏傳會拋出 `TypeError`），由入口把這次 Lambda 呼叫的 context 交進來；擷取 worker 用 `context.get_remaining_time_in_millis()` 算完成期限，打包 worker 收下但不使用。沒帶 `_worker_type` 時當成 `photos`（一樣要 `photos` 在集合裡才會執行），類型不在集合裡或不認得就忽略，並印出一行 `worker_event_ignored` 紀錄（不寫入、不拋錯）。紀錄是一行純 JSON，欄位有：`event`（固定是 `worker_event_ignored`）、`reason`、`worker_type`（事件的 `_worker_type`，沒帶時記成 `photos`，不是字串時記成 `null`）、`accepted_types`（這個入口負責的類型，由小到大排序），以及事件的 `job_id`、`package_id` 是字串時才帶（不記錄整個事件）。`reason` 有三種：`invalid_type`（事件有帶 `_worker_type`，但它不是字串）、`not_accepted`（類型是字串，但不在 `worker_types` 裡）、`not_registered`（類型在 `worker_types` 裡，但沒有任何已載入的 worker 模組登記它）。這行紀錄不受 `DEBUG_MODE` 影響；執行 worker 時不印。照片函式與打包服務函式各寫在自己的日誌群組（打包服務是 `/aws/lambda/<stack 名稱>-python-packager`），可用 CloudWatch Logs Insights 以 `event = "worker_event_ignored"` 查詢。`worker_types` 必填、沒有預設值，空集合代表什麼都不執行，傳字串會拋出 `TypeError`。註冊表是同一個行程共用的，只靠「有沒有匯入某個 worker 模組」決定會不會執行，可能讓入口跑到別人的 worker，所以由每個入口明列自己負責的類型
  - `invoke_async(context, worker_type, payload)`：讓這支 Lambda 函式以非同步方式（`InvocationType: Event`）呼叫自己，把 worker 排進背景執行
  - `invoke_sync(function_name, payload, *, read_timeout_seconds=25)`：以 `InvocationType: RequestResponse` 同步呼叫另一支 Lambda 函式，回傳它的 JSON 物件（`dict`）。只呼叫一次、不重試（被呼叫的操作可能不能重複執行，例如每次都會建立新的打包文件）：Lambda client 以 `botocore.config.Config(retries={"total_max_attempts": 1}, connect_timeout=5, read_timeout=<read_timeout_seconds>)` 建立，關閉 SDK 自己的重試；讀取逾時預設 25 秒，刻意短於 API Gateway 的 30 秒整合逾時，呼叫端才不會在使用者已收到錯誤後還在等。被呼叫端自己又會同步呼叫別的函式時，內層要傳比外層短的 `read_timeout_seconds`：`jobs/client.py` 等任務服務 15 秒，比照片函式等打包服務的 25 秒短，打包服務才會在照片函式放棄等待之前先結束，不會在使用者收到 500 之後還建立打包。每次呼叫才建立 client（與 `invoke_async` 相同）
  - `ServiceThrottledError`：被呼叫的函式被 Lambda 節流（`client.exceptions.TooManyRequestsException`），這次呼叫沒有執行
  - `ServiceInvocationError`：被呼叫的函式執行失敗（回應帶 `FunctionError`），或回傳的內容不是 JSON 物件。這兩個例外各自獨立、互不繼承，呼叫端可以只攔節流；節流以外的 boto3 錯誤（包括讀取逾時）不攔截
- 目前註冊的 worker：`photos`（`extraction/naver.py`）、`package`（`packager/worker.py`）；各入口負責的類型：照片函式 `{"photos"}`（只匯入 `extraction.naver`）、打包服務函式 `{"package"}`（只匯入 `packager.worker`）

### 任務服務 `jobs/`

`jobs/` 放任務規則，也是任務服務函式（`<stack 名稱>-python-jobs`）執行的程式。照片函式仍在自己的行程裡直接使用 `jobs.service`（建立任務、擷取 worker 寫回結果、狀態查詢）；打包服務函式不載入 `jobs.service` 與 `jobs.repository`，只經 `jobs.client` 同步呼叫任務服務函式。任務服務的內部 API 有八個操作：兩個讀取類的 `get`、`get_packageable`，以及 change `01-add-job-service-write-operations` 新增的六個寫入類操作 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`。六個寫入操作的呼叫者是 Go 函式：Go 1.0.7（change `02-switch-go-to-job-service`）起，提交入口與背景 worker 都經 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`（同步呼叫）與 `complete`、`fail`（非同步呼叫）使用任務服務，不再自己讀寫 S3 的 `jobs/`（Go 角色的 S3 權限由 02 的第二個 PR 收回，兩個 PR 的順序見 `infra/README.md` 的「Go 改經任務服務的部署順序（兩個 PR）」）；照片函式仍用 `jobs.service` 的舊函式。任務服務函式因此有兩類呼叫者：打包服務函式（`get_packageable`，經 `jobs.client`）與 Go 函式（六個寫入操作，經 Go 的 `apps/backend-go/job_service_client.go`）。任務服務的角色本來就有 `jobs/*` 的讀寫，所以模板不變。新舊兩組建立與寫回函式（照片函式用的 `create`／`complete`／`fail`，與任務服務用的 `create_submission`／`complete_claimed`／`fail_claimed`）規則不同，並存只是過渡，#69 讓一般任務改用新的一組之後，會移除舊的一組。任務服務函式另外回應 API Gateway 的 `GET /api/jobs/{job_id}`，由 `routes/jobs.py` 處理（見「路由層」）；它不經內部 API，內部 API 只管其他函式的同步呼叫，不處理 HTTP 事件。

- `src/jobs/api.py` — 任務服務的內部 API，只在任務服務函式執行。`handle_request(event, context)` 接受 Lambda 直接呼叫的事件（同步的 `RequestResponse`；`complete` 與 `fail` 是非同步的 `Event`），把請求交給 `jobs.service`，回傳能直接序列化成 JSON 的 `dict`；不含任務規則，也不直接碰 S3（不匯入 `jobs.repository` 與 `storage`）。`context` 用不到，只為了和其他入口的內部 API 介面一致。操作名稱與錯誤代號是 `data_models` 的 `JobServiceOperation`、`JobServiceErrorCode`（`StrEnum`），和 `jobs/client.py` 共用同一份。欄位的格式檢查都在這個模組，`jobs.service` 假設收到的值已經檢查過；請求裡多出的欄位忽略。八個操作：
  - `{"op": "get", "job_id": <非空字串>}`：套用狀態查詢的規則（逾期的處理中任務先收斂成 `failed`），成功回 `{"ok": true, "job": {...}}`。目前還沒有呼叫者（照片函式的 `status` action 與 `GET /api/jobs/{job_id}` 都經 `routes/job_responses.py` 在自己的行程直接用 `jobs.service.get`，不經這個內部 API），先固定錯誤代號，之後直接使用
  - `{"op": "get_packageable", "job_id": <非空字串>}`：同樣先收斂，任務收斂後已完成才回 `{"ok": true, "job": {...}}`
  - `{"op": "create", "job_id": <小寫 UUID>, "blog_url": <非空字串>, "parser": "ai"}`：建立提交的 AI 任務（`jobs.service.create_submission`），成功回 `{"ok": true, "created": <布林>, "next": <下一步>, "job": {...}}`。`job_id` 由呼叫端指定（就是提交的 Idempotency-Key），同一個請求重送是安全的：任務不存在就建立（`created: true`、`next: "dispatch"`，期限是建立時間加 480 秒，常數 `SUBMISSION_LIFETIME_SECONDS`，其餘欄位形狀同 `contracts/job/cases.json` 的 `new_pending`）；已存在就依重送規則回傳下一步（`created: false`），判斷順序固定：保存的 `parser` 與請求不同回 `conflict`（`field: "parser"`）；`blog_url` 不同回 `conflict`（`field: "blog_url"`）；已受理（`dispatch_confirmed_at` 或 `worker_claimed_at` 不是 `null`）回 `accepted`，不看狀態與期限、不寫入；`failed` 回 `failed`；`completed` 回 `accepted`；`processing` 而且還沒到期限回 `dispatch`；`processing` 而且已到（含）期限，就以 ETag 條件寫入逾時失敗結果並回 `failed`；保存的狀態不認得，或處理中任務的 `expires_at` 不是整數，回 `malformed`。`next` 是 `data_models.JobSubmissionNext`，只有三種：`dispatch`（派送背景 worker）、`accepted`（回 202，不派送）、`failed`（回已保存的失敗），呼叫端只依它決定回應，不必自己判斷是否已受理或逾期。`parser` 這次只接受 `"ai"`；`blog_url` 不檢查是不是 Naver 文章網址，原樣保存、比較時逐字比對，網址規則由提交入口負責
  - `{"op": "confirm_dispatch", "job_id": ...}` 與 `{"op": "reject_dispatch", "job_id": ...}`：記錄派送的結果，成功回 `{"ok": true, "next": "accepted" | "failed", "job": {...}}`。已受理或 `completed` 的任務不寫入、回 `accepted`；`failed` 不寫入、回 `failed`；`processing` 而且還沒有受理時，`confirm_dispatch` 寫入 `dispatch_confirmed_at` 與 `updated_at` 後回 `accepted`，`reject_dispatch` 把任務改成 `failed`（結果是三個計數 0、`image_urls` 空、`errors` 只有「服務暫時無法開始處理這篇文章，請稍後再重新提交。」、`elapsed_time` 0）後回 `failed`。兩者都不比較期限，也不看 `parser`；已經逾期但還沒有受理紀錄的任務，確認派送照樣寫入，之後由狀態查詢收斂
  - `{"op": "claim", "job_id": ..., "claim_token": <小寫 UUID>, "request_id": <非空字串>, "parser": "ai"}`：讓 worker 認領任務，同一個任務只能認領一次，成功回 `{"ok": true, "job": {...}}`。判斷順序固定，期限排在已認領之前：任務不存在回 `not_found`；保存的 `parser` 與請求不同回 `conflict`（`field: "parser"`）；狀態不是 `processing` 回 `not_processing`；`expires_at` 不是整數回 `malformed`；已到（含）期限，先以 ETag 條件寫入逾時失敗，寫入成功之後才回 `expired`；已認領時，同一個 `claim_token` 回已保存的任務（不寫入，所以同一個認領代號重送得到相同結果），不同的代號或舊的認領沒有記代號回 `already_claimed`；其餘以 ETag 條件寫入 `worker_claimed_at`、`updated_at`、`worker_claim_token`、`worker_request_id`。`claim_token` 由 worker 每次執行產生，Lambda 的 request id 另外記在 `worker_request_id`、不當成認領代號：Lambda 重送同一個背景事件時 worker 會產生新代號，得到 `already_claimed` 而不再解析，所以每個任務最多一次付費解析
  - `{"op": "complete", "job_id": ..., "claim_token": <小寫 UUID>, "result": <JSON 物件>}` 與 `{"op": "fail", "job_id": ..., "claim_token": <小寫 UUID>, ...}`：worker 寫回已完成或已失敗的結果，成功回 `{"ok": true, "job": {...}}`；`fail` 的 `result`（JSON 物件）與 `timed_out`（必須是 `true`，表示 worker 的解析期限已到，由任務服務寫入 `timeout_result`，worker 不必自己保留逾時訊息）剛好要帶其中一個。判斷順序固定：任務不存在回 `not_found`；狀態不是 `processing` 回 `not_processing`（已完成與已失敗的任務一律不覆蓋）；`worker_claim_token` 不是這個代號（沒有人認領、舊的認領沒有記代號都算）回 `claim_mismatch`；`expires_at` 不是整數回 `malformed`；已到（含）期限，先以 ETag 條件寫入逾時失敗，寫入成功之後才回 `expired`；其餘以 ETag 條件寫入新的 `status`、`result`、`updated_at`。期限以任務服務處理這次呼叫時的時間判斷，不是 worker 送出時的時間，所以期限之後送到的結果不會出現 `completed`，而是收斂成逾時失敗（維持「期限之後不會出現 `completed`」）；這兩個操作不看 `parser`
  - 寫入操作的共同規則：任務服務在函式內讀任務（含 ETag）、判斷、以 ETag 條件寫入（`create` 建立新任務時用「只在不存在時寫入」），被別人搶先就重讀重判，最多 3 次（`jobs/service.py` 的 `_WRITE_ATTEMPTS`）；呼叫端不做條件寫入，所以任何回應都不帶 ETag。逾期一律指現在時間大於等於 `expires_at`，逾時結果一律是 `timeout_result(job, now)`。連續 3 次被搶先時，同步操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`）回 `unavailable`；`complete` 與 `fail` 不轉成錯誤代號，讓 `JobConflictError` 往外拋，這次呼叫以函式錯誤結束，由 Lambda 重試非同步事件
  - `job` 是操作之後保存的任務文件（有寫入時是寫入的內容，沒有寫入時是讀到的內容；`get` 與 `get_packageable` 是收斂之後保存的內容），原樣回傳，不挑欄位（形狀由 `contracts/job` 固定）。六個寫入操作的請求與回應範例放在 `contracts/job/operations.json`（格式見 `contracts/job/README.md`），由 `tests/test_job_operation_contracts.py` 逐一以任務服務入口執行；Go 的 `apps/backend-go/job_service_client_test.go` 以同一份檔案測試客戶端組出的請求與對回應的解讀，所以改了請求或回應的形狀、新增範例，Go 的測試也要一起通過
  - 規則失敗回 `{"ok": false, "error": {"code": <代號>, "message": <訊息>, "retryable": <布林>}}`；代號、訊息與 `retryable` 由 `_ERROR_DETAILS` 對照表決定，一個代號只有一種訊息，見下表。事件不是物件、沒有 `op` 或 `op` 不是上面八個之一、`job_id` 缺少或不是非空字串，或寫入操作缺少它需要的欄位、欄位格式不對，一律回 `bad_request`，這時不讀寫 S3。寫入操作欄位格式不對的例子：`create` 的 `job_id` 與 `claim`、`complete`、`fail` 的 `claim_token` 不是小寫 UUID、`blog_url` 或 `request_id` 不是非空字串、`parser` 不是 `"ai"`、`result` 不是 JSON 物件、`fail` 的 `result` 與 `timed_out` 沒有剛好帶一個、`timed_out` 不是剛好的 `true`
  - `not_ready` 另外帶 `status`（已保存的狀態，不是字串時是 `null`）與 `is_ai`（布林），不帶給使用者看的訊息：訊息由打包服務的 `rejection_message(status, is_ai=...)` 決定；`conflict` 另外帶 `field`（`parser` 或 `blog_url`）；`not_processing` 另外帶 `status`（已保存的狀態，不是字串時是 `null`）
  - 其他例外（例如 S3 的 `AccessDenied`）不攔截，讓這次呼叫以函式錯誤結束，呼叫端與錯誤監控才看得到
  - `job_result_ignored` 紀錄：`complete` 與 `fail` 通常以非同步呼叫送來，呼叫端收不到回傳值，函式正常結束時 Lambda 也不會重送，所以這兩個操作只要沒有成功（回了錯誤代號，包括 `bad_request`），`handle_request` 就以 `helper.log_event` 印一行 `{"event": "job_result_ignored", "op": <complete 或 fail>, "job_id": <任務 ID>, "reason": <錯誤代號>}`；沒有這行，就查不到 worker 的結果為什麼沒寫進去
    - 欄位（依印出的順序）：`event` 固定是 `job_result_ignored`；`op` 是 `complete` 或 `fail`；`job_id` 只在請求的 `job_id` 是字串時才有（空字串也算字串，其他型別不放、也不轉成字串）；`reason` 是回傳值的錯誤代號，可能是 `not_found`、`not_processing`、`claim_mismatch`、`expired`、`malformed`、`bad_request`；`status` 只有 `reason` 是 `not_processing` 時才有，值是已保存的任務狀態（取回傳值 `error.status`，不是字串時為 `null`），其他 `reason` 都不帶。`status` 是 `completed` 代表同一個認領代號的結果重複送達；`failed` 代表結果送到之前，任務已經被狀態查詢（輪詢 `GET /api/jobs/{job_id}` 走 `jobs.service.get`，期限一到就把處理中的 AI 任務收斂成 `failed`）或別的寫入收斂成失敗，也就是被丟掉的付費結果。其他 `reason` 的已保存狀態都是固定的（`expired` 已收斂成 `failed`、`claim_mismatch` 仍是處理中），或沒有任務（`not_found`）、沒有讀任務（`bad_request`），所以不帶
    - 什麼時候印：只有 `op` 是 `complete`／`fail` 而且回傳值是錯誤時才印；成功不印，其他操作的錯誤也不印。連續 3 次被搶先（`JobConflictError`）與其他規則以外的例外不攔截，這次呼叫以函式錯誤結束，Lambda 會重試非同步事件（失敗會出現在 Lambda 的錯誤指標），這時不印 `job_result_ignored`，改印下面的 `job_result_failed`
    - 不受 `DEBUG_MODE` 控制；寫在任務服務函式的日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`，以 CloudWatch Logs Insights 用 `event = "job_result_ignored"` 查詢，再依 `reason` 分類
  - `job_result_failed` 紀錄：`complete` 與 `fail` 以函式錯誤結束時（連續 3 次被搶先的 `JobConflictError`，或 S3 的 `SlowDown`、`AccessDenied` 這類規則以外的例外），`handle_request` 先以 `helper.log_event` 印一行 `{"event": "job_result_failed", "op": <complete 或 fail>, "job_id": <任務 ID>, "error_type": <例外的類別名稱>}`，再用原本的例外往外拋（同一個例外物件，不包裝）。模板沒有設定 `EventInvokeConfig`，Lambda 對非同步事件預設再重試 2 次，用完後事件直接丟棄，也沒有失敗時的轉送目的地；原本日誌只剩不含任務 ID 的 traceback（`JobConflictError` 的訊息不帶 ID），所以要在例外往外拋之前把任務 ID 與例外類別名稱留下來。`job_id` 只在請求的 `job_id` 是字串時才有；只記類別名稱，不記例外訊息；只有 `complete` 與 `fail` 的例外才印，其他操作的例外不印；這時不印 `job_result_ignored`。同樣不受 `DEBUG_MODE` 控制，寫在任務服務函式的日誌群組，以 `event = "job_result_failed"` 查詢
  - 觀察被丟掉的付費結果：任務服務被節流或執行失敗時，`complete` 的非同步重試可能拖過期限，已付費的結果被丟掉，任務改成逾時失敗；這是「期限之後不會出現 `completed`」的取捨，接受。被節流時 Lambda 會在之後重送；函式錯誤時的重送要等更久（AWS 文件寫第一次重試約在 1 分鐘後，這個 change 沒有實測），期限前最後一分多鐘送出的結果只要失敗一次就會逾期。結果拖過期限才送到時，任務多半已經被輪詢收斂成 `failed`，所以回的是 `not_processing`，不是 `expired`，只查 `expired` 會漏掉最擔心的情況。02 上線後的確認與之後的日常檢查都看這三個訊號：
    1. 在任務服務的日誌群組以 CloudWatch Logs Insights 查 `event = "job_result_ignored" and op = "complete" and (reason = "expired" or (reason = "not_processing" and status = "failed"))`（例如 `filter event = "job_result_ignored" and op = "complete" and (reason = "expired" or (reason = "not_processing" and status = "failed")) | stats count()`），筆數就是被丟掉的付費結果。`status = "completed"` 的 `not_processing` 是同一個認領代號的結果重複送達，不是被丟掉的結果，不算
    2. 同一個日誌群組查 `event = "job_result_failed" and op = "complete"`，筆數是以函式錯誤結束、交給 Lambda 重試的結果；重試成功就不會再出現在第 1 項，重試用完被丟棄的事件，看第 3 項的 `AsyncEventsDropped`
    3. 任務服務函式的 Lambda 指標 `Throttles`、`Errors`、`AsyncEventsDropped`（`AWS/Lambda` 命名空間；`AsyncEventsDropped` 是非同步事件重試用完、被丟棄的筆數）
  - 並行名額的風險：任務服務同時承接不受節流的 `GET /api/jobs/{job_id}` 輪詢與內部寫入，帳戶並行上限是 10、無法保留並行數；輪詢量大時會擠掉 `create`／`claim`（回 503，可恢復）與 `complete`（結果被丟掉）。上面三個訊號出現時再評估：對 `GET /api/jobs/{job_id}` 加節流（平台 patch），或用同一個映像拆出只收內部呼叫的函式

| 情況 | `code` | `message` | `retryable` | 會回它的操作 |
| --- | --- | --- | --- | --- |
| 任務不存在（`JobNotFoundError`，收斂過程中讀不到也算） | `not_found` | 任務不存在 | `false` | `get`、`get_packageable`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`（`create` 任務不存在就建立，不會回它） |
| 任務尚未完成或已失敗（`JobNotReadyError`），另帶 `status` 與 `is_ai` | `not_ready` | 任務尚未完成或已失敗，不能打包 | `false` | 只有 `get_packageable` |
| AI 任務資料格式錯誤（`MalformedJobError`）：`expires_at` 無法判斷、保存的狀態不認得 | `malformed` | 任務資料格式錯誤 | `false` | 八個操作都會 |
| 條件寫入連續被搶先（`JobConflictError`） | `unavailable` | 任務狀態更新發生競爭，請稍後重試。 | `true` | `get`、`create`、`confirm_dispatch`、`reject_dispatch`、`claim` |
| 無法辨識的內部請求 | `bad_request` | 無法辨識的任務服務請求 | `false` | 所有操作 |
| 請求與已保存的任務不符（`JobRequestMismatchError`），另帶 `field`：`parser` 或 `blog_url` | `conflict` | 請求與已保存的任務不符 | `false` | `create`、`claim` |
| 任務已經結束（`JobNotProcessingError`），另帶 `status`：已保存的狀態，不是字串時為 `null` | `not_processing` | 任務已經結束 | `false` | `claim`、`complete`、`fail` |
| 任務已被其他 worker 認領（`JobAlreadyClaimedError`） | `already_claimed` | 任務已被其他 worker 認領 | `false` | 只有 `claim` |
| 任務不是由這個認領代號認領（`ClaimMismatchError`） | `claim_mismatch` | 任務不是由這個認領代號認領 | `false` | `complete`、`fail` |
| 任務已逾期（`JobExpiredError`）：逾時失敗已經寫入，任務已收斂成 `failed` | `expired` | 任務已逾期 | `false` | `claim`、`complete`、`fail` |

`unavailable` 是唯一可以重試的代號。`get_packageable` 連續被搶先時不回 `unavailable`：它的規則改成重讀並以已保存的狀態回 `not_ready`，所以讀取類只有 `get` 會回 `unavailable`；寫入類只有 `create`、`confirm_dispatch`、`reject_dispatch`、`claim` 會回它，`complete` 與 `fail` 連續被搶先時改成讓這次呼叫以函式錯誤結束，交給 Lambda 重試非同步事件。

- `src/jobs/client.py` — 打包服務函式呼叫任務服務的客戶端：`get_packageable(job_id)` 經 `workers.invoke_sync` 同步呼叫（只試一次、不重試，讀取逾時 15 秒：任務服務的執行上限 10 秒再留 5 秒給冷啟動，並短於照片函式等打包服務的 25 秒），成功回傳任務文件（`dict`）。和 `packager/client.py` 不同，它會解讀結果，把任務規則的失敗還原成 `jobs.errors` 的同一組例外（`not_found` 是 `JobNotFoundError`、`not_ready` 是帶 `status` 與 `is_ai` 的 `JobNotReadyError`、`malformed` 是 `MalformedJobError`），所以打包的錯誤處理不必改。函式名稱讀環境變數 `JOB_SERVICE_FUNCTION_NAME`（模板以任務服務函式的 `Ref` 提供，只設定在打包服務函式），每次呼叫才讀；沒設定或是空字串時拋出 `RuntimeError`（「JOB_SERVICE_FUNCTION_NAME 未設定」），不呼叫 Lambda。節流原樣拋出 `workers.ServiceThrottledError`；任務服務執行失敗、回傳的內容不是 JSON 物件，或結果的形狀不對（`ok` 不是布林、成功卻沒有 `job` 物件、失敗卻沒有 `error` 物件或 `code`／`message` 不是字串、`not_ready` 的 `status` 不是字串或 `null`、`is_ai` 不是布林），以及錯誤代號不認得（包括 `bad_request` 與 `unavailable`），都拋出 `workers.ServiceInvocationError`，不猜測。只匯入 `workers`、`jobs.errors`、`data_models` 與標準函式庫，不匯入 `jobs.service`、`jobs.repository`、`jobs.api`、`storage` 與 `helper`
- `src/jobs/errors.py` — 任務規則的九個具名例外：讀取規則用的四個（`JobNotFoundError`、`JobConflictError`、`MalformedJobError`、`JobNotReadyError`），以及寫入操作用的五個（`JobRequestMismatchError`、`JobNotProcessingError`、`JobAlreadyClaimedError`、`ClaimMismatchError`、`JobExpiredError`），只匯入標準函式庫。客戶端匯入這裡，才不會連帶把 `jobs.repository` 與 `storage` 載入打包服務；`jobs.service` 從這裡匯入（九個全部都有用到），所以 `job_service.JobNotFoundError` 這類既有寫法照常可用，前四個例外的基底類別與 `JobNotReadyError(status, is_ai)` 的欄位都沒變
- `src/jobs/repository.py` — 任務文件與擷取 log 的讀寫，只負責「放在哪裡、怎麼讀寫」，不含任務規則。`create_job_if_absent(job_id, job)` 只在任務文件不存在時才建立（經 `storage.s3.write_json_if_absent`），已存在就拋出 `ConditionalWriteConflict`、既有的任務保持原樣，給 `create` 用
- `src/jobs/service.py` — 任務規則：建立任務與記錄提交、派送的結果、認領與寫回結果、逾期任務收斂（AI 任務與一般任務）、判斷能不能打包、寫回結果與 log。規則結果以九個具名例外回報（定義在 `jobs/errors.py`），由呼叫端對應成 HTTP 回應、內部 API 的錯誤代號或打包失敗訊息。建立與寫回結果有兩組函式，規則不同，並存只是過渡：舊的一組給照片函式用（`create`、`complete`、`fail`，直接覆蓋任務文件，不做條件寫入）；新的一組給任務服務的六個寫入操作用（`create_submission`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete_claimed`、`fail_claimed`），一律先讀任務（含 ETag）、判斷，再以 ETag 條件寫入。#69 讓一般任務改用新的一組之後，移除舊的一組
  - 新的一組（對應 `jobs/api.py` 的寫入操作，判斷順序見上面 `jobs/api.py` 的條目）：`create_submission(job_id, blog_url, parser)` 回 `SubmissionResult(created, next, job)`，`next` 是 `data_models.JobSubmissionNext`，期限是建立時間加 `SUBMISSION_LIFETIME_SECONDS`（480 秒，提交專用，和一般任務的 `REGULAR_JOB_LIFETIME_SECONDS`（300 秒）是兩回事，兩個值不要混用）；`confirm_dispatch(job_id)` 與 `reject_dispatch(job_id)` 回 `DispatchResult(next, job)`；`claim(job_id, claim_token, request_id, parser)` 回認領之後（或同一個代號重送時已保存）的任務文件；`complete_claimed(job_id, claim_token, result)` 與 `fail_claimed(job_id, claim_token, *, result=None, timed_out=False)` 回寫入之後的任務文件，`fail_claimed` 的 `result` 與 `timed_out` 兩個都給或都沒給是程式寫錯，拋出 `ValueError`，不轉成錯誤代號。共同的重試由 `_retry_on_conflict` 與 `_read_decide_write` 處理：條件寫入被搶先就重讀重判，最多 3 次，用完拋出 `JobConflictError`。`claim`、`complete_claimed`、`fail_claimed` 遇到逾期時，要等逾時失敗結果條件寫入成功之後才拋出 `JobExpiredError`；寫入被搶先時先重讀重判，不會直接拋出（所以逾時結果被搶先時，可能重讀後發現別人已經寫入完成結果，改回報任務已結束）。欄位格式（小寫 UUID、`result` 是 JSON 物件等）由 `jobs/api.py` 先檢查，這裡不重複檢查
  - 一般任務的期限：`create` 寫入 `expires_at = created_at + 300`（常數 `REGULAR_JOB_LIFETIME_SECONDS`）。`regular_job_deadline(job)`：`expires_at` 是整數（不含布林值）時用它；否則 `created_at` 是整數或浮點數（不含布林值）時，期限是 `created_at + 300`（功能上線前建立、沒有 `expires_at` 的舊任務就是這樣推算）；兩者都沒有就沒有期限。期限欄位格式不對時改用 `created_at`，不拋 `MalformedJobError`
  - 逾期收斂：`get`（狀態查詢）與 `get_packageable`（打包入口與打包 worker）讀到逾期的 `processing` 任務（AI 或一般任務）時，以 ETag 條件寫入改成 `failed`，結果是 `timeout_result(job, now)`（形狀同擷取結果，`errors` 只有一句：一般任務是「照片擷取逾時，請重新提交文章。」，AI 任務是「AI 解析逾時，請重新提交文章。」）。條件寫入被搶先就重讀重判，最多 3 次。狀態查詢因此回 HTTP 500 `failed`；打包回 409（一般任務的訊息是「照片擷取已失敗，無法打包，請重新提交文章。」）。持續競爭時，狀態查詢回 503，打包依已保存的狀態回 409。打包入口與打包 worker 的 `get_packageable` 由任務服務函式執行（打包服務經 `jobs.client` 呼叫它），所以這一條路徑上的收斂寫入由任務服務執行，打包服務的日誌看不到這筆寫入；任務服務的日誌在 `/aws/lambda/<stack 名稱>-python-jobs`
  - `get_processing(job_id)`：擷取 worker 開始前讀任務，只回傳存在且為 `processing` 的任務，不收斂、不寫入
  - `JobNotFoundError`：任務不存在（收斂過程中讀不到也算）
  - `JobConflictError`（`RuntimeError`）：條件寫入連續 3 次被搶先，呼叫端稍後重試才有機會成功。`get` 收斂逾期任務（AI 或一般任務）時會拋出；六個新的寫入函式（`create_submission`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete_claimed`、`fail_claimed`）的條件寫入用完 3 次也會拋出。內部 API 對前四個同步操作回 `unavailable`，`complete_claimed` 與 `fail_claimed` 不轉成錯誤代號，讓這次呼叫以函式錯誤結束
  - `MalformedJobError`（`ValueError`）：任務的 AI 欄位格式錯誤，無法判斷是否逾期；一般任務的期限欄位格式不對時改用 `created_at`，不會拋。提交、確認派送、拒絕派送讀到不認得的任務狀態（不是處理中、已完成、已失敗），以及認領與寫回結果讀到處理中任務的 `expires_at` 不是整數，也用它回報
  - `JobNotReadyError`：任務還不能打包（尚未完成或已失敗），AI 任務與一般任務都會拋出；只帶已保存的狀態與是否為 AI 任務（`is_ai`），訊息由打包決定
  - `JobRequestMismatchError(field)`：同一個任務 ID 已經存在，但這次提交（`create_submission`）或認領（`claim`）的 `parser` 或網址和保存的不一樣；`field` 是不符的欄位，只會是 `"parser"` 或 `"blog_url"`（`claim` 只會是 `"parser"`）
  - `JobNotProcessingError(status)`：任務已經不是處理中（已完成或已失敗），所以不能再認領或寫入結果；`status` 原樣保存已保存的狀態，不一定是字串，轉成 `null` 由內部 API 負責
  - `JobAlreadyClaimedError`：任務已被別的認領代號認領（含舊的認領沒有記代號），只由 `claim` 拋出
  - `ClaimMismatchError`：任務不是由這個認領代號認領（沒有人認領、舊的認領沒有記代號都算），只由 `complete_claimed`、`fail_claimed` 拋出
  - `JobExpiredError`：任務已到期限，逾時失敗結果已經條件寫入成功，任務已收斂成 `failed`；由 `claim`、`complete_claimed`、`fail_claimed` 拋出

**#69 的一般任務怎麼沿用這些操作**：這個 change 不實作，只確認欄位與語意不必另開操作。#69 規劃讓 `POST /api/photos` 的提交改由任務服務接收，照片函式只剩擷取 worker、由任務服務在背景觸發，所以下面以「提交入口」與「擷取 worker」兩個角色描述：

- 提交入口的 `create`：`parser` 這次只接受 `"ai"`，#69 再增加一般任務的值（接受更多值不影響現有呼叫者）。8 分鐘期限（`SUBMISSION_LIFETIME_SECONDS`）適用 `create` 建立的全部任務；`job_id` 就是 Idempotency-Key，所以一般任務也必須帶鍵
- 一般任務沒有派送確認：提交入口不呼叫 `confirm_dispatch`，任務在被認領前都算沒有受理，重送時 `create` 回 `dispatch`，重複派送由 `claim` 去重；派送被確定拒絕時可用 `reject_dispatch`
- 擷取 worker 以 `claim` 認領（帶自己的 `parser`），以非同步的 `complete`／`fail` 寫回，計時到期用 `fail` 的 `timed_out`；被節流時交給 Lambda 的非同步重試

這組操作沒有涵蓋、#69 要另外處理的五件事（都是新增，不改這六個操作的介面）：

1. 擷取 log 仍寫在 `jobs/{job_id}/{job_id}_logs.json`：收回照片函式的 `jobs/*` 權限時，要新增保存 log 的操作，或把 log 搬到別的位置
2. 任務服務要能非同步觸發擷取 worker：主 spec「The job service answers internal requests」現在寫任務服務不能呼叫任何 Lambda 函式（SHALL NOT invoke any Lambda function），#69 要改這條，並給任務服務角色呼叫權限
3. 欄位格式檢查只在 `jobs/api.py`：任務服務自己的 HTTP 提交路由若像 `routes/job_responses.py` 那樣直接呼叫 `jobs.service`，會繞過檢查，要經同一段檢查
4. 一般任務改用 `claim` 後，Lambda 重送同一個事件不會再重跑擷取（#125 記錄現在照片函式記憶體用完後會重跑），這是行為變更，要寫進 #69 的 spec
5. 結果大小的檢查在呼叫端：任務服務不檢查 `complete` 的結果大小。Go 的客戶端以實際送出的 JSON 請求大小判斷（`complete` 與 `fail` 都一樣，超過 256 KiB 就不送，剛好 256 KiB 仍送），worker 收到 `request_too_large` 時改送帶固定說明的 `fail`；擷取 worker 也要自己檢查

### 擷取 `extraction/`

- `src/extraction/naver.py` — Naver Blog 一般擷取：Playwright 擷取、去重、依編號排序，以及註冊為 `photos` 的擷取 worker。結果經 `jobs.service.complete`／`fail` 寫回，log 經 `jobs.service.save_extraction_log` 寫入
  - `download_images_from_naver_blog`：driver 啟動前建立 `<系統暫存目錄>/naver-extraction` 並把 `TMPDIR` 指向它，同一段時間也以 `browser_cleanup.core_dumps_disabled()` 把 `RLIMIT_CORE` 的 soft limit 設成 0（driver 與它啟動的 Chromium 繼承後，當掉時不寫 core dump），driver 啟動後兩者立刻還原；瀏覽器啟動後，不論正常結束、提早 return 或拋出例外，都以 `finally` 關閉剛好一次；離開後刪除這個專用目錄；瀏覽器開啟的第一個網址就是傳進來的正規網址，函式不再改寫它（原本把 `m.blog.naver.com` 以字串取代成 `blog.naver.com` 的步驟已刪除，手機版與大小寫不同的寫法在檢查時就整理成桌面版，修正 #140）
  - 擷取 worker（`handle_extraction_worker`）依程式順序執行：開始前檢查（`get_processing` 回 `None`，或已過完成期限，就不擷取，也不寫任何 S3 物件，連擷取 log 都不保存，以免蓋掉前一次執行留下的 log；改以 `helper.log_event` 印一行 `{"event": "extraction_skipped", "job_id", "reason"}`，`reason` 是 `job_not_processing` 或 `finishing_deadline_passed`。Lambda 預設的非同步重試因此不會蓋掉已結束的任務）→ 網址檢查（`blog_url.normalize_blog_url`，提交入口用的是同一個函式，排在兩個略過檢查之後、清理與啟動瀏覽器之前：不合格就不清理、不啟動瀏覽器、不擷取，改由 `_reject_job_for_blog_url` 依序處理：印一行 `{"event": "extraction_rejected", "job_id", "reason": "blog_url_not_allowed"}`（紀錄不含網址）→ 保存擷取 log → 任務改成 `failed`、結果是 `{"error": <不合格訊息>}`。先存 log 再標失敗，是因為任務一旦是 `failed`，Lambda 重試會被開始前檢查略過，拒絕紀錄就補不回來；保存 log 或標失敗出錯時例外往外拋，任務仍在處理中，重試在完成期限之前執行時會再拒絕一次補完；重試時已過完成期限則照開始前檢查略過，任務之後由查詢狀態時的逾時收斂成失敗。worker 開始時的 debug log 只記 `job_id`，網址通過檢查後只記一行「檢查通過」、不記網址，所以被拒絕的網址不會進入保存的擷取 log（Lambda 入口在 `DEBUG_MODE` 開啟時仍會印出整個事件，見 #143）。這點和略過不同，略過時不保存 log；標成失敗而不是略過，是因為略過的任務要等期限才會變成「照片擷取逾時」，訊息會誤導使用者。合格時交給擷取的是 `normalize_blog_url` 回傳的正規網址（一律是桌面版主機），瀏覽器第一個開啟的就是它，不再用其他方式改寫）→ `start` 清理 → 啟動 `threading.Timer` → 擷取 → 依寫回權寫入結果 → 取消計時器 → 等已經開始的逾時處理做完（最多 10 秒，`_TIMEOUT_HANDLER_WAIT_SECONDS`；逾時處理結束時以 `threading.Event` 通知，不用 `timer.join`）→ `end` 清理 → 保存 log。完成期限 = min(呼叫結束時間, 任務期限) − 20 秒（`_FINISH_RESERVE_SECONDS`，和 Go 的 `parserPublishReserve` 相同；任務沒有可用的期限欄位時只看呼叫結束時間），呼叫結束時間 = 開始時間 + `context.get_remaining_time_in_millis()`（毫秒換算成秒）
  - 寫回權：主執行緒與計時器靠同一把鎖決定，先取得寫回權的一方才寫任務文件，另一方不寫。計時器到時把任務標成 `failed`（逾時結果）並保存 log，在 Lambda 裡也停止瀏覽器行程；之後擷取才回傳的結果或例外不寫任務文件。主執行緒在 `finally` 等候前會先把還沒人取得的寫回權收起來，逾時處理就不可能在 worker 返回之後才開始；不等的話，handler 返回後 Lambda 凍結執行環境，逾時處理剩下的工作會在下一次呼叫繼續，可能停掉下一個任務的瀏覽器。取得寫回權後寫入 S3 失敗會往外拋，交給 Lambda 的非同步重試
  - 記憶體用完時整個行程會被直接停掉，計時器也救不了；這種任務要等之後的查詢靠期限收斂（建立後 5 分鐘）才會變成 `failed`
- `src/extraction/browser_cleanup.py` — 擷取用的瀏覽器清理：專用暫存目錄 `naver-extraction` 的建立與刪除、停止前一次留下的瀏覽器行程（只在 Lambda 裡，即 `AWS_LAMBDA_FUNCTION_NAME` 有設定且不是空字串時才動作；比對 `PLAYWRIGHT_BROWSERS_PATH`（只採用絕對路徑而且不是 `/`）與 Playwright 套件內附的 driver 目錄，逐個參數比對命令列，不停止自己）、在 Lambda 裡刪除系統暫存目錄第一層名稱以 `core.` 開頭的一般檔案（`remove_core_dumps`；Chromium 當掉時核心寫的 core dump，例如 `core.chrome-headless.17`，一個就佔掉 512 MB `/tmp` 約一半；不刪資料夾、不跟隨符號連結）、量測暫存空間。另提供 `core_dumps_disabled()`，給 driver 啟動時暫時把 `RLIMIT_CORE` 的 soft limit 設成 0。每次清理以 `helper.log_event` 印出一行 `extraction_resources` 紀錄，欄位有 `event`、`phase`（`start`／`end`）、`job_id`、`removed_bytes`（刪掉的專用目錄檔案與 `core.` 檔案的 `st_size` 加總；core dump 是稀疏檔案，標示大小可能遠大於實際佔用，實際用量看 `tmp_used_bytes`）、`stopped_processes`、`tmp_used_bytes`、`tmp_free_bytes`、`largest_tmp_entries`（最多 5 筆 `{"name", "bytes"}`，由大到小），不受 `DEBUG_MODE` 控制；任何一步失敗只記進 log、該欄位為 `null`，不影響任務結果。紀錄寫在照片函式的日誌群組，可用 `event = "extraction_resources"` 篩選。測試以 `tempfile.tempdir`、`browser_cleanup.PROC_ROOT`、`browser_cleanup.stop_process` 替換，不碰真的行程與暫存目錄

### 打包服務 `packager/`

打包規則（下面的 `selection`、`filenames`、`fetcher`、`archive`、`repository`、`service`、`worker`）在打包服務函式執行；照片函式的路由不直接使用它們，只經 `client.py` 以同步呼叫轉給打包服務；打包服務自己的 HTTP 路由（`routes/packages.py`）則在同一個行程直接呼叫 `api.py`，不經 `client.py`。

- `src/packager/client.py` — 照片函式呼叫打包服務的客戶端：`request_package(job_id, indices)` 與 `get_package(package_id)` 經 `workers.invoke_sync` 同步呼叫（只試一次），回傳打包服務的結果物件，不解讀內容（結果對應成 HTTP 回應由 `routes/photos.py` 與 `routes/package_responses.py` 負責）。函式名稱讀環境變數 `PACKAGER_FUNCTION_NAME`（模板以打包服務函式的 `Ref` 提供），每次呼叫才讀；沒設定或是空字串時拋出 `RuntimeError`（「PACKAGER_FUNCTION_NAME 未設定」），不呼叫 Lambda。只匯入 `workers`、`data_models` 與標準函式庫，不匯入 `packager.service`、`packager.api` 等打包內部模組
- `src/packager/api.py` — 打包服務的內部 API，只在打包服務函式執行。`handle_request(event, context)` 接受 Lambda 直接呼叫（`RequestResponse`）的事件（照片函式經 `packager.client` 送來的），也被打包服務自己的 `routes/packages.py` 在同一個行程直接呼叫（送進來的內部請求相同）；把請求交給 `packager.service`，回傳能直接序列化成 JSON 的 `dict`；不含打包規則，也不匯入 `routes` 或 `response_builder`（HTTP 狀態碼只由 routes 層決定：照片函式的 `routes/photos.py` 與打包服務的 `routes/packages.py` 都經 `routes/package_responses.py` 對應狀態碼）。HTTP 事件不會送到這裡：打包服務的入口先把 HTTP 事件交給 `routes.packages`。操作名稱與錯誤代號是 `data_models` 的 `PackagerOperation`、`PackagerErrorCode`（`StrEnum`），和 `packager/client.py`、`routes/package_responses.py` 的狀態碼對照表共用同一份
  - `{"op": "request_package", "job_id": <非空字串>, "indices": <任何 JSON 值，可省略>}`：套用打包的提交規則（驗證 `indices` 格式 → 經任務服務確認任務能不能打包 → 查快取 → 建立打包並派送 worker），成功回 `{"ok": true, "cached": <bool>, "package": {...}}`；`indices` 原樣交給打包規則驗證，沒帶時打包全部照片
  - `{"op": "get_package", "package_id": <非空字串>}`：套用查詢狀態的規則，成功回 `{"ok": true, "package": {...}}`
  - `package` 是 `PackageView` 的六個欄位：`package_id`、`status`、`download_url`、`file_count`、`file_size`、`error`；不適用時 `download_url` 與 `error` 是 `null`，`file_count` 與 `file_size` 是 `0`
  - 規則失敗回 `{"ok": false, "error": {"code": <代號>, "message": <訊息>, "retryable": <布林>}}`，代號與訊息見下表。`retryable` 只有 `unavailable` 是 `true`（任務服務沒有並行名額，稍後重送同一個請求有機會成功），其他代號都是 `false`（原樣重送都不會成功）；事件不是物件、沒有 `op`、不認得的 `op`、缺少或不是非空字串的識別碼，一律回 `bad_request`，這時不讀寫 S3
  - `unavailable` 只有 `request_package` 會回：任務服務被 Lambda 節流（`workers.ServiceThrottledError`，這次呼叫沒有執行）時，`packager.api` 轉成 `unavailable`，訊息是 `packager.service.PACKAGE_BUSY_MESSAGE`（「打包服務忙碌中，請稍後再試。」，和打包服務本身被節流時照片函式回的訊息相同）；這時沒有查快取、沒有建立打包、沒有派送 worker。只攔節流這一種服務層的失敗
  - 其他例外（例如 S3 的 `AccessDenied`，或任務服務執行失敗、回傳的內容不是預期的形狀、`JOB_SERVICE_FUNCTION_NAME` 沒設定）不攔截，讓這次呼叫以函式錯誤結束，呼叫端與錯誤監控才看得到

| 情況 | `code` | `message` | HTTP 回應（照片函式與打包服務的新路由相同） |
| --- | --- | --- | --- |
| `indices` 有帶但不是整數陣列（`InvalidIndicesError`） | `invalid`（只用於這一種情況） | 照片選擇格式錯誤，請重新選擇照片後再試一次。 | 400 |
| 任務不存在（`JobNotFoundError`） | `not_found` | 任務不存在 | 404 |
| 任務尚未完成或已失敗（`JobNotReadyError`） | `not_ready` | `rejection_message(status, is_ai=...)` 的四種訊息之一 | 409 |
| AI 任務資料格式錯誤（`MalformedJobError`） | `malformed` | AI 任務資料格式錯誤，無法打包。 | 500 |
| 打包不存在（`PackageNotFoundError`） | `not_found` | 打包任務不存在 | 404 |
| 任務服務沒有並行名額、呼叫被 Lambda 拒絕（`workers.ServiceThrottledError`，只有 `request_package`）；唯一 `retryable` 為 `true` 的代號 | `unavailable` | 打包服務忙碌中，請稍後再試。 | 503 |
| 無法辨識的內部請求 | `bad_request` | 無法辨識的打包服務請求 | 不轉成 HTTP 回應，以未處理的錯誤結束（API 回 500） |

- `src/packager/selection.py` — `indices` 格式驗證、快取鍵（SHA-256 前 16 字元）、依索引選出網址與相簿位置
- `src/packager/filenames.py` — ZIP 內檔名：所有任務共用一套規則（`unique_zip_filenames`），無法使用原始檔名時以相簿位置命名為 `photo_<位置>.jpg`
- `src/packager/fetcher.py` — 核准圖片主機清單（環境變數 `IMAGE_HOSTS`，只設定在打包服務函式，照片函式沒有；上限為三個主機：`postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net`、`blogfiles.pstatic.net`）、網址與逐跳轉址驗證（所有任務）、被擋主機的 JSON 紀錄、併發下載
- `src/packager/archive.py` — 把下載好的圖片寫成 ZIP，回傳檔案大小
- `src/packager/repository.py` — 打包文件、快取索引、ZIP 上傳與存在檢查、預先簽名下載連結、打包 log
- `src/packager/service.py` — 快取能否重用、建立並派送打包、查詢打包狀態、不能打包時的拒絕訊息（`rejection_message`，依任務種類與狀態共四種）。確認任務能不能打包一律經 `jobs.client.get_packageable`，不匯入 `jobs.service`；任務服務忙碌時入口與 worker 共用的訊息是 `PACKAGE_BUSY_MESSAGE`
- `src/packager/worker.py` — 註冊為 `package` 的打包 worker，只負責串起流程：取任務（經 `jobs.client` 向任務服務詢問）、選圖、下載、寫 ZIP、上傳、更新狀態、保存打包 log

同一個行程裡取得任務一律經 `jobs.service`，不直接讀 `jobs.repository`，否則會繞過逾時收斂（AI 與一般任務都有）。打包服務函式不載入它們：任務由任務服務函式讀取與收斂，打包服務只經 `jobs.client` 同步呼叫它，所以打包程式不再直接讀寫 `jobs/`。打包服務的角色沒有任何 `jobs/*` 權限（第二個 PR 已收回），任務只能經任務服務取得，見「部署」。打包自己的資料（打包文件、ZIP、快取索引、打包 log）都放在 `packages/` 底下。

### 儲存 `storage/`

- `src/storage/s3.py` — 唯一的 S3 出口：唯一的 S3 client 與 bucket 名稱（讀 `S3_BUCKET_NAME`，沒設定時用 `naver-blog-download-jobs`）
  - 一般讀取：只把 `NoSuchKey` 當成不存在，其他錯誤照常往外拋
  - 寬鬆讀取與存在檢查：任何 S3 錯誤都當成沒有，給快取索引與 ZIP 存在檢查用
  - 條件寫入：帶 `IfMatch`（`write_json_if_match`，物件在讀取之後被別人更新時）或帶 `IfNoneMatch="*"`（`write_json_if_absent`，只在物件不存在時才寫入、已存在不覆蓋，給建立任務用），條件衝突（S3 回 412 或 409）時都拋出同一個 `ConditionalWriteConflict`；其他 S3 錯誤（例如 `AccessDenied`）照常往外拋，不當成衝突
- `src/storage/keys.py` — 所有 S3 存放位置的唯一定義（見下方「存放位置」）

### 共用基礎設施

- `src/blog_url.py` — Naver 部落格單篇文章網址的檢查與正規化：提交入口（`routes/photos.py` 的 `_handle_submit`）與擷取 worker（`extraction/naver.py` 的 `handle_extraction_worker`）共用同一套規則，規則的唯一依據是 `photo-jobs` 需求「Photo jobs accept only single Naver blog article URLs」。`normalize_blog_url(value)` 合格時回傳正規網址（`https://blog.naver.com/<部落格 ID>/<文章編號>`：一律是桌面版主機，部落格 ID 以 UTF-8 編碼、除了 ASCII 字母、數字、`-`、`_` 以外的位元組寫成 `%` 加兩位大寫十六進位，文章編號原樣保留、前導零不去掉），不合格回傳 `None`，任何型別的輸入都不拋例外；`BLOG_URL_REJECTED_MESSAGE` 是不合格時的固定訊息「請貼上單篇 Naver 部落格文章的網址。」（和 Go 的 `invalidArticleURLMessage` 是同一句），不帶使用者送來的文字。實作照規則逐步切開原始字串，不用 `urllib.parse.urlsplit`（它會默默刪掉 tab 與換行，也把反斜線、空的連接埠當成合法寫法），前後空白也不用 `str.strip()`（它認得的空白比 Unicode 的 `White_Space` 多，連 U+001F 這類控制字元都算）；只匯入標準函式庫（`re`、`string`、`unicodedata`、`typing`、`urllib.parse`），是純函式、不連網，不碰 boto3 與 Playwright。Web、Go 後端與這個模組用同一份案例檔 `contracts/job/blog_urls.json` 測試，所以規則改了，要先改 `photo-jobs` spec 與案例檔，再改三邊的實作；規則的完整清單寫在模組與 `normalize_blog_url` 的 docstring，改規則時，README 與 `docs/` 下的兩份說明也要同步更新。
- `src/data_models.py` — `JobStatus`、`PackageStatus`、`PhotoAction` enum，任務服務內部 API 的 `JobServiceOperation`（操作名稱：`get`、`get_packageable`、`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`，共八個）與 `JobServiceErrorCode`（錯誤代號：`not_found`、`not_ready`、`malformed`、`unavailable`、`bad_request`、`conflict`、`not_processing`、`already_claimed`、`claim_mismatch`、`expired`，共十個）兩個 `StrEnum`（任務服務與 `jobs/client.py` 共用同一份，兩邊的代號不會各寫一份字串），任務服務提交相關操作（`create`、`confirm_dispatch`、`reject_dispatch`）成功時告訴呼叫端下一步的 `JobSubmissionNext`（`dispatch`、`accepted`、`failed`，`StrEnum`），打包服務內部 API 的 `PackagerOperation`（操作名稱：`request_package`、`get_package`）與 `PackagerErrorCode`（錯誤代號：`invalid`、`not_found`、`not_ready`、`malformed`、`unavailable`、`bad_request`）兩個 `StrEnum`（打包服務、`packager/client.py` 與 `routes/package_responses.py` 的狀態碼對照表共用同一份，代號不會各寫一份字串），`DownloadResult` dataclass
- `src/helper.py` — 工具函式（debug 輸出、log 收集 `get_logs`／`clear_logs`、時間計算、不受 `DEBUG_MODE` 控制的 JSON 事件紀錄 `log_event`）。`log_event` 印出時把 UTF-8 無法編碼的字元（例如落單的代理字元）寫成 `\uXXXX` 跳脫，整行仍是合法 JSON，印紀錄不會因內容拋錯。log list 是模組層級的清單，`debug_print`、`log_entry`、`log_event` 都會收進去；每次 Lambda 呼叫開始時由三個入口（照片函式、打包服務、任務服務）清空，worker 開始時也會清空，所以寫進 S3 的 log 檔只有這次 worker 執行的紀錄。新增 Lambda 入口時，也要在入口開頭呼叫 `helper.clear_logs()`。
- `src/response_builder.py` — HTTP 回應格式建構（含 CORS headers）。`build_response(status_code, body, extra_headers=None)` 每次回傳新的 headers dict（`CORS_HEADERS` 的複本），`extra_headers` 只加在這一次回應（同名時覆寫這次回應的值），不會動到 `CORS_HEADERS`，也不影響同一個執行環境之後的回應；兩條 GET 路由就是用它加上 `Cache-Control: no-store`。`build_cors_preflight()` 也每次回傳新的 dict。只有 `routes/` 底下的模組與 `app.py` 可以匯入它（見「模組依賴方向」）

### 模組依賴方向

依賴只能由上往下：routes／worker → service → repository → storage。

- 同一個套件內用自己的 repository；跨套件只經由對方的 service。跨函式是例外：打包規則在另一支函式，照片函式的路由只經 `packager.client`（再經 `workers.invoke_sync`）呼叫打包服務函式，不匯入 `packager.service`；任務的讀取與逾期收斂在任務服務函式，打包服務只經 `jobs.client`（再經 `workers.invoke_sync`）呼叫它，不匯入 `jobs.service` 與 `jobs.repository`。`jobs/client.py` 只匯入 `workers`、`jobs.errors`、`data_models` 與標準函式庫，所以客戶端不會帶進任務儲存。測試看守的是結果（打包服務入口的匯入鏈不含 `jobs.service` 與 `jobs.repository`，見下方），不是這份匯入清單本身：客戶端多匯入別的模組，只要沒有連帶載入這兩個模組，測試仍會通過
- 只有 `jobs/repository.py` 與 `packager/repository.py` 可以匯入 `storage`
- 只有 `workers.py` 與 `storage/s3.py` 可以匯入 `boto3`；`botocore` 只有 `storage/s3.py` 可以匯入，`workers.py` 是唯一例外，且只能匯入 `botocore.config`（用 `Config` 關閉同步呼叫的 SDK 重試，不能匯入 `botocore.exceptions` 等其他模組）；只有 `storage/s3.py` 可以呼叫 `boto3.client("s3")`
- 打包服務入口不載入擷取程式：從 `src/packager_app.py` 出發的匯入鏈（含寫在函式裡的匯入，以及匯入子模組時一併載入的上層套件）不能包含 `extraction` 或 `playwright`，而且 `routes` 套件底下只能有 `routes`、`routes.packages`、`routes.package_responses`（以允許清單看守，新增的路由模組預設不會被打包服務載入）。換入口的好處建立在打包服務不載入 Playwright 上，違反時測試會列出完整的匯入鏈與每一步的檔案與行號
- 照片函式入口不載入打包 worker 與打包規則：從 `src/app.py` 出發的匯入鏈（展開方式同上）不能包含 `packager.worker` 與 `packager.service`，而且 `routes` 套件底下只能有 `routes`、`routes.photos`、`routes.job_responses`、`routes.package_responses`（同樣以允許清單看守）。打包只經 `packager.client` 同步呼叫打包服務，照片函式一載入它們，就會又註冊打包 worker、又能自己建立打包；違反時同樣列出完整的匯入鏈與每一步的檔案與行號
- 任務服務入口只載入任務程式：從 `src/job_service_app.py` 出發的匯入鏈（展開方式同上）不能包含 `extraction`、`packager` 底下的模組與 `playwright`，而且 `routes` 套件底下只能有 `routes`、`routes.jobs`、`routes.job_responses`（同樣以允許清單看守，新增的路由模組預設不會被任務服務載入；任務服務要回應自己的 HTTP 路由，所以載入自己的路由模組與共用的回應對照）。任務服務只做任務的讀取與收斂，載入不相干的模組只會讓它帶著不相干的程式冷啟動，各函式的邊界也會重新混在一起；違反時同樣列出完整的匯入鏈與每一步的檔案與行號
- 打包服務入口不載入任務規則與任務儲存：從 `src/packager_app.py` 出發的匯入鏈（展開方式同上）不能包含 `jobs.service` 與 `jobs.repository`。打包服務只經 `jobs.client` 向任務服務取得任務，一載入它們，就可能繞過任務服務直接讀寫 `jobs/`；打包服務角色已沒有任何 `jobs/*` 權限，這樣的讀寫在正式環境會被 S3 以 `AccessDenied` 擋下，這條邊界測試讓問題在合併前就失敗，不必等到部署後才發現；違反時同樣列出完整的匯入鏈與每一步的檔案與行號
- 只有 `routes/` 底下的模組與三個入口（`app.py`、`job_service_app.py`、`packager_app.py`）可以匯入 `routes` 套件；只有 `routes/` 底下的模組與 `app.py` 可以匯入 `response_builder`。`jobs/`、`packager/`、`storage/` 這些規則層與儲存層不碰 HTTP，HTTP 狀態碼與回應形狀只在路由層決定。光看三個入口的匯入鏈擋不住這件事（例如 `jobs/api.py` 匯入 `routes.job_responses`，它仍然在任務服務的允許清單裡），所以匯入方向另外看守
- 程式裡以 `jobs/`、`packages/` 開頭的字串常數（不含 docstring 與註解）只能出現在 `src/storage/keys.py`，存放位置只定義一次
- `src` 底下的 job_store 資料夾已經移除，裡面不能再有任何 `.py` 檔
- 這些規則由 `tests/test_architecture_boundaries.py` 看守（用 `ast` 解析原始碼，不需要 AWS 設定），違反時會列出違規的檔案與行號

### 存放位置

六個位置都只在 `src/storage/keys.py` 定義：

| 用途 | S3 key |
| --- | --- |
| 任務結果 | `jobs/{job_id}/{job_id}_results.json` |
| 擷取 log | `jobs/{job_id}/{job_id}_logs.json` |
| 打包結果 | `packages/{package_id}/{package_id}_results.json` |
| ZIP | `packages/{package_id}/images.zip` |
| 快取索引 | `packages/cache/{cache_key}.json` |
| 打包 log | `packages/{package_id}/{package_id}_logs.json` |

- S3 一般讀取只把 `NoSuchKey` 當成不存在。照片函式、打包服務與任務服務的執行角色在每個環境都有整個 bucket 的 `s3:ListBucket`，所以讀不到物件時 S3 回 `NoSuchKey`。寬鬆讀取（快取索引與 ZIP 存在檢查）照舊把任何 S3 錯誤當成沒有快取，理由是快取讀取失敗時重新打包，不讓整個請求失敗

### 部署

後端沒有手動部署腳本，也沒有 Makefile 部署目標。所有 AWS 資源都由 `infra/` 的 CloudFormation 模板定義：

- **正式**：合併到 `main` 後由 Backend CD 經 CloudFormation 部署（OIDC 取得部署角色，只更新 `prod-photo-resources`）。API Gateway（`prod-api-gateway`）由 Platform CD 部署。
- **測試**：手動觸發 Deploy Test workflow，輸入要部署的分支或 commit；模板與參數檔一律取自 `main`。
- **帳戶基礎 stack**：本機以暫時啟用的 `naver-prod-deployer` 部署，不由 CD 部署。
- 函式的記憶體、逾時、環境變數與 IAM 權限以 `infra/photo-resources.yaml` 為唯一來源；不要在主控台或用 AWS CLI 手動修改，下次部署會被蓋回。要改就改模板。
- **打包服務函式與三個 PR 的部署順序**：同一份模板還定義打包服務函式 `<stack 名稱>-python-packager`（與照片函式同一個映像，以 `ImageConfig.Command` 換入口，2048 MB、120 秒、`/tmp` 512 MB，有自己的角色與日誌群組 `/aws/lambda/<stack 名稱>-python-packager`，並匯出 `<環境>-PackagerFunctionArn`）。照片函式靠環境變數 `PACKAGER_FUNCTION_NAME`（值是打包服務函式的名稱，由模板以 `!Ref` 提供）找到它，並有呼叫它的權限；沒設定時 `packager/client.py` 拋出 `RuntimeError`。拆分分成三個 PR 依序上線：
  1. 第一個（已完成，不升後端版號）：帳戶基礎模板放行 `prod-photo-resources-*`，photo-resources 模板加入打包服務函式、角色與日誌群組，照片函式多了 `PACKAGER_FUNCTION_NAME` 與呼叫權限。
  2. 第二個（已完成，後端 2.1.1，2026-12-11 正式部署）：照片函式的 `package` 與 `package_status` 改成同步呼叫打包服務；當時照片函式仍保留 `packages/*` 權限、`IMAGE_HOSTS` 與打包 worker 的註冊（`WORKER_TYPES` 含 `package`），用來處理部署當下已排入佇列、送到照片函式的打包 worker 事件。
  3. 第三個（已完成，後端 2.1.2，2026-12-11 正式部署）：照片函式交出打包相關的東西。受管政策不再有 `packages/*` 的 S3 權限（測試環境也不再有放棄分段上傳的權限），照片函式也沒有 `IMAGE_HOSTS`（只剩打包服務函式有）；`app.py` 不再匯入 `packager.worker`，`WORKER_TYPES` 只剩 `{"photos"}`，收到 `package` 的 worker 事件直接忽略；邊界測試看守照片函式的匯入鏈不含 `packager.worker` 與 `packager.service`。原計畫要距第二個 PR 的正式部署至少 6 小時才合併：模板沒有設定 `EventInvokeConfig`，Lambda 預設把非同步事件保留最長 6 小時，部署前已排給照片函式的打包 worker 事件要先處理完，否則收權限後這些打包會一直停在 `processing`。實際由擁有者決定提早合併（距第二個 PR 的部署 57 分鐘），合併後確認正式環境沒有打包停在 `processing`。

  各步驟的測試、預覽變更清單與回復順序（要先 revert 第三個 PR，再 revert 第二個）見 `infra/README.md` 的「打包服務拆分的部署順序」。
- **任務服務函式與兩個 PR 的部署順序**：同一份模板還定義任務服務函式 `<stack 名稱>-python-jobs`（與另外兩支函式同一個映像，以 `ImageConfig.Command` 換成 `job_service_app.lambda_handler`，1024 MB、10 秒、`/tmp` 512 MB，環境變數只有 `S3_BUCKET_NAME` 與 `DEBUG_MODE`，有自己的角色 `<stack 名稱>-python-jobs-role` 與日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`，並匯出 `<環境>-JobServiceFunctionArn`，後端 2.3.0 時還沒有匯入方，平台 1.3.0 上線後由 `<環境>-api-gateway` 匯入，用來接 `GET /api/jobs/{job_id}`，見下一項）。角色只有寫自己的日誌、`jobs/*` 的 `s3:GetObject` 與 `s3:PutObject`、整個 bucket 的 `s3:ListBucket`，不能呼叫任何函式，也沒有 `packages/*` 的權限。打包服務靠環境變數 `JOB_SERVICE_FUNCTION_NAME`（值是任務服務函式的名稱，由模板以 `!Ref` 提供，只有打包服務函式有）找到它，並有呼叫它的權限（Sid `LambdaJobServiceInvoke`）；沒設定或是空字串時 `jobs/client.py` 拋出 `RuntimeError`。拆分分成兩個 PR 依序上線：
  1. 第一個（已完成，後端 2.2.2，2026-12-15 正式部署）：新增任務服務函式、角色、日誌群組與匯出；打包服務多了 `JOB_SERVICE_FUNCTION_NAME` 與呼叫權限，程式改經任務服務。當時打包服務角色仍保留 `jobs/*` 的讀寫（`S3JobStorage`），讓部署當下還在執行的舊程式照常讀 `jobs/`。
  2. 第二個（已完成，後端 2.2.3，2026-12-15 正式部署；第一個 PR 正式部署並確認後才合併）：移除打包服務角色的 `S3JobStorage` 與相關的暫時註解，從此打包服務沒有任何 `jobs/*` 權限，photo-resources 模板裡 `jobs/*` 只剩照片函式的受管政策與任務服務的角色有。合約測試斷言打包服務角色沒有任何 `jobs/*` 動作。

  分兩個 PR 的原因：同一次 stack 更新裡，函式的程式與角色的權限不保證同時生效，部署當下正在執行的打包服務呼叫還是舊程式，會直接讀 `jobs/`。分開後，舊程式在收回權限前就已經停止。不必像打包服務拆分的第三個 PR 等 6 小時：Lambda 處理排隊中的非同步事件時，執行的是函式當下的程式，所以第一個 PR 部署後，排隊中的打包 worker 事件都由新程式（經任務服務）處理。

  對外行為不變，只多一種失敗：任務服務沒有並行名額時，`package` 回 503「打包服務忙碌中，請稍後再試。」，已排入的打包 worker 把打包標成 `failed`（錯誤是同一句訊息，不下載圖片）。一次 `package` 請求在呼叫任務服務的期間同時佔 3 個並行名額（照片函式、打包服務、任務服務），打包 worker 開始時還會再呼叫一次任務服務。

  各步驟的測試、預覽變更清單與回復順序（要先 revert 第二個 PR，再 revert 第一個；revert 第一個 PR 後，因為刪除政策是 `RetainExceptOnCreate`，任務服務的函式、角色與日誌群組會留在帳戶裡）見 `infra/README.md` 的「任務服務拆分的部署順序（兩個 PR）」。第二個 PR 收回權限之後，目前的模板不能搭配早於 `backend-v2.2.2` 的映像（舊程式會直接讀 `jobs/`，被 S3 以 `AccessDenied` 擋下，所有打包都會失敗），回復的下限見同一份文件的「回復的下限」。
- 後端程式、photo-resources 模板（`infra/photo-resources.yaml`）或它的正式參數檔（`infra/params/prod-photo-resources.json`）有變動，都要 bump `pyproject.toml` 的 `project.version`，否則 Backend CD 只會略過並以 notice 列出尚未部署的變更，不會部署。API Gateway 的模板（`infra/platform/api-gateway.yaml`）或它的正式參數檔（`infra/params/prod-api-gateway.json`）有變動，要 bump `infra/platform/VERSION`，由 Platform CD 部署，不必 bump 後端版號。兩條 CD 只套用正式參數檔：只改測試參數檔（`infra/params/test-*.json`）時，合併到 `main` 後以 Deploy Test 套用到測試環境（Deploy Test 的模板與參數檔一律取自 `main`），不必 bump 正式版號。改版號請在 `apps/backend` 執行 `uv version --bump patch`（或 `minor`、`major`），它會一併更新 `uv.lock` 裡記錄的專案版號；手動改了 `pyproject.toml` 的版號就要接著執行 `uv lock`，否則 CI 的 `uv sync --locked` 會失敗（`tests/test_build_config_versions.py` 也會檢查兩邊的版號是否相同）。
- **三條資源路由與兩個 PR 的部署順序**（change `add-job-and-package-routes`）：`GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}` 分成兩個 PR 依序上線（2026-12-16 都已上線：`backend-v2.3.0`、`platform-v1.3.0`）：
  1. 第一個（後端 2.3.0）：三支函式都換成新映像，新程式能回應三條新路由（任務服務回 `GET /api/jobs/{job_id}`，打包服務回另外兩條），但 API Gateway 還沒設定這些路由，所以收不到這類請求；`POST /api/photos` 與它的舊 action 不變。
  2. 第二個（平台 1.3.0）：`infra/platform/api-gateway.yaml` 加上三條路由、整合與呼叫權限（經 `<環境>-JobServiceFunctionArn`、`<環境>-PackagerFunctionArn` 接到任務服務與打包服務），兩個環境的 CORS 允許方法加上 `GET`。

  順序是先後端、後平台，不能顛倒：要等 Backend CD 部署成功、三支函式都換成新映像，才合併平台 PR。順序反過來時，新路由會打到舊程式：舊的任務服務與打包服務把 HTTP 事件當成無法辨識的內部請求，回不含 `statusCode` 的 `bad_request` 物件，API Gateway 會把它當成 HTTP 200 的內容送出（不是 404）。平台 1.3.0 上線後，`prod-photo-resources` 的映像最早只能回復到 `backend-v2.3.0`；要退得更早，須先回復平台。回復的下限與部署順序的細節見 `infra/README.md` 的「回復的下限」與「三條發版線的部署順序」。
- 新增或調整路由時，Lambda 的路由在 `src/routes/`（寫法見「新增路由方式」），API Gateway 的路由與呼叫權限在 `infra/platform/api-gateway.yaml`，兩個檔案都要改，兩個版號也都要 bump（後端 `pyproject.toml` 與 `infra/platform/VERSION`）。要照順序分成兩個 PR：先合併並發布後端（handler 上線），確認 Backend CD 部署成功後，再以另一個 PR bump 平台版號加路由（規則見 `infra/README.md` 的「三條發版線的部署順序」；同一個 PR 同時 bump 兩個版號時，兩條 CD 同時執行、不保證順序）。

### 測試

- `tests/api.http` — REST Client API 測試檔（變數從 `.env` 讀取），有 `POST /api/photos` 各 action 的範例，以及三條資源路由的範例（`GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`，平台 1.3.0 起可用）
- `tests/flow_fakes.py` — 流程測試的替身（記憶體 S3、Lambda、擷取與圖片下載），不匯入後端任何模組。`api_request(body, *, path, method, stage, route_key, path_parameters)` 組出 API Gateway v2 格式的請求事件：`route_key` 沒給時是 `"<method> <path>"`，服務路由的測試要給 `"GET /api/jobs/{job_id}"` 這種帶 `{}` 的路由鍵，`path_parameters`（例如 `{"job_id": "j1"}`）有給才放進事件，`body` 傳 `None` 時事件的 `body` 也是 `None`（模擬沒有請求內容的 GET）。`lambda_context` 提供 `get_remaining_time_in_millis()`（預設 120 秒，可用 `remaining_time_ms` 指定）；`FakeExtraction.before_call` 是擷取開始時呼叫的掛勾。記憶體 S3 的 `put_object` 支援 `IfMatch` 與 `IfNoneMatch="*"` 兩種條件寫入：帶 `IfNoneMatch="*"` 時物件已存在就拋出與真實 S3 相同的 `PreconditionFailed`（HTTP 412）、不覆蓋既有內容，不存在才照常寫入；`IfNoneMatch` 是 `"*"` 以外的值時拋出 `ValueError`，讓誤用直接失敗。Lambda 替身 `FakeLambda` 支援兩種呼叫：
  - 非同步呼叫（`Event`）只記進 `invocations`（也就是 worker 派送），不會執行任何東西
  - 同步呼叫（`RequestResponse`）依 `FunctionName` 執行 `register` 登記的處理函式，並記進另一份 `sync_invocations`，所以既有測試對 `invocations` 的斷言仍然只代表「派送了幾個 worker」。照正式環境跨過 Lambda 邊界的樣子模擬：事件與回傳值都經過 JSON 序列化再解析（處理函式回傳 dataclass 這類不能轉成 JSON 的值，測試會失敗）；處理函式拋出例外時不讓例外穿出 `invoke()`，改回 `FunctionError: "Unhandled"`；`throttle_next_call()` 安排下一次呼叫被節流（拋出替身自己的 `exceptions.TooManyRequestsException`），`respond_to_next_call_with(content)` 安排下一次呼叫回傳指定內容（例如不是 JSON 物件）；兩者都有可省略的 `function_name` 參數，帶了就只影響下一次呼叫那個函式的同步呼叫，其他函式的呼叫照常執行、也不會用掉這個安排。同步呼叫巢狀發生時（照片函式 → 打包服務 → 任務服務），測試才能只讓任務服務那一段被節流；斷言同步呼叫次數時要依函式名稱篩選，因為 `sync_invocations` 同時有「照片函式 → 打包服務」與「打包服務 → 任務服務」兩段
- `tests/flow_wiring.py` — 流程測試的接線處：匯入後端前先把 `IMAGE_HOSTS` 設為正式模板給打包服務函式的三個主機，並把環境變數 `PACKAGER_FUNCTION_NAME` 與 `JOB_SERVICE_FUNCTION_NAME` 設成兩個替身的函式名稱（常數 `PACKAGER_FUNCTION_NAME`、`PACKAGER_FUNCTION_ARN`、`JOB_SERVICE_FUNCTION_NAME` 與 `JOB_SERVICE_FUNCTION_ARN`）；把替身接到後端模組的 mock 都集中在這裡；`install_backend_fakes` 會把 `tempfile.tempdir` 換成每個測試自己的暫存目錄，worker 的清理與量測不碰開發機真的暫存目錄；共用任務案例的路徑 `SHARED_JOB_CASES_PATH` 指向 repo 根目錄的 `contracts/job/cases.json`，任務服務寫入操作範例的路徑 `SHARED_JOB_OPERATIONS_PATH` 指向 `contracts/job/operations.json`，文章網址案例的路徑 `SHARED_BLOG_URL_CASES_PATH` 指向 `contracts/job/blog_urls.json`。`test_routes.py` 與 `test_ai_image_download.py` 會直接匯入後端模組，搬移時要一併更新它們的 import。三個入口的分派方式：
  - `Entry` 列出三個入口（`PHOTO` 是 `app.lambda_handler`，`PACKAGER` 是 `packager_app.lambda_handler`，`JOB_SERVICE` 是 `job_service_app.lambda_handler`），`packager_context()` 與 `job_service_context()` 是打包服務與任務服務自己的 Lambda context（函式名稱與 `invoked_function_arn` 都和原函式、彼此不同）
  - Lambda 替身登記了打包服務與任務服務的處理函式，所以原函式以 `PACKAGER_FUNCTION_NAME` 同步呼叫時，會真的執行打包服務的入口；打包服務再以 `JOB_SERVICE_FUNCTION_NAME` 同步呼叫時，會真的執行任務服務的入口
  - 任務服務的處理函式執行期間，以 `mock.patch.object(helper, "_logs", [])` 換上自己的 log 清單，結束（含拋出例外）後還原：正式環境的任務服務在另一個行程，它入口的 `helper.clear_logs()` 不會清掉打包 worker 收集的紀錄，流程測試在同一個行程裡巢狀執行，不隔開的話，打包 worker 存下的打包 log 會少掉呼叫任務服務之前的紀錄，結果與正式環境不同
  - `Backend.run_dispatched_workers` 依 `Event` 呼叫的函式 ARN，把事件交給原函式或打包服務的入口（任務服務沒有背景 worker，不會有 `Event` 呼叫送給它）
  - `Backend.handle_event` 照正式環境的流向分派：`_worker_type` 是 `package` 的 worker 事件交給打包服務入口，其他事件交給原函式入口；`Backend.handle_event_at(entry, event)` 指定入口（包括任務服務），給「入口忽略不負責的 worker 事件」、直接測任務服務入口這類測試使用
- `tests/test_architecture_boundaries.py` — 模組邊界看守（S3 出口、botocore 匯入、存放位置、匯入方向、打包服務入口的匯入鏈不含擷取與 Playwright、照片函式入口的匯入鏈不含 `packager.worker` 與 `packager.service`、任務服務入口的匯入鏈不含 `extraction`、`packager` 與 `playwright`、打包服務入口的匯入鏈不含 `jobs.service` 與 `jobs.repository`；三個入口各自的 `routes` 允許清單；只有 `routes/` 底下的模組與三個入口可以匯入 `routes` 套件、只有 `routes/` 底下的模組與 `app.py` 可以匯入 `response_builder`）；`ScanSanityTests` 另外確認從三個入口展開的匯入鏈走得到該有的模組（照片函式走到 `request_body`、`routes.photos`、`routes.job_responses`、`routes.package_responses`，任務服務走到 `jobs.api`、`jobs.service`、`jobs.repository`、`routes.jobs`、`routes.job_responses`，打包服務走到 `jobs.client`、`jobs.errors`、`routes.packages`、`routes.package_responses`），不是空轉而讓看守永遠通過
- `tests/test_http_helpers.py` — HTTP 輔助函式的單元測試：`router.is_http_api_event` 只對 API Gateway 的 HTTP 請求回傳 `True`（內部請求、worker 事件與非 dict 事件都回 `False`，不拋例外）；`build_response`、`build_cors_preflight` 每次回傳獨立的 headers，`extra_headers` 只出現在那一次回應，共用的 `CORS_HEADERS` 不變；`flow_fakes.api_request` 不帶新參數時事件內容與原本相同
- `tests/test_resource_routes.py` — 三條資源路由的測試：事件直接交給任務服務或打包服務的入口（`Backend.handle_event_at`）。涵蓋任務進度（五種存放狀態的狀態碼與內容和 `status` action 相同，只多 `Cache-Control: no-store`）、打包（九種結果與舊的 `package`、`package_status` action 各用全新的後端與相同的存放資料比對，建立或重用打包與派送 worker 的次數也相同）、任務服務被節流回 503 且沒有建立打包、各種缺少識別碼與請求內容不合格的 400 不讀寫 S3 也不呼叫 Lambda、不讀 GET 的請求內容、讀打包文件遇到 S3 `AccessDenied` 時以例外結束、內部 API 回 `bad_request` 時拋出 `ServiceInvocationError`、未知 `routeKey` 回 404 並留下 `http_route_unknown` 紀錄（沒有讀 S3）、`Cache-Control` 只有 GET 路由帶（同一個行程裡之後的 POST 與照片函式不帶），以及內部請求與 worker 事件照舊處理
- `tests/test_route_table_template.py` — API Gateway 模板（`infra/platform/api-gateway.yaml`）與任務服務、打包服務路由對照表（`routes.jobs`、`routes.packages` 的 `_ROUTES`）的比對，涵蓋三件事。模板解析：逐行讀模板（不依賴 YAML 套件），每條路由都必須讀得出 `RouteKey`、`Target` 指向的整合，以及整合 `IntegrationUri` 匯入的名稱，名稱必須是 `PythonFunctionArn`、`GoFunctionArn`、`JobServiceFunctionArn`、`PackagerFunctionArn` 之一（照片函式與 Go 函式的路由只認得、不比對），讀不出來、匯入其他名稱，或路由、整合帶 `Condition` 都會失敗；`Type`、`RouteKey`、`Target` 與匯入名稱加單引號或雙引號都照常解析，和 Go 端一致。每個服務在模板裡都至少要有一條路由，否則比對會空轉。單向比對：匯入 `JobServiceFunctionArn` 的路由鍵都要在 `routes.jobs` 的 `_ROUTES` 裡，匯入 `PackagerFunctionArn` 的都要在 `routes.packages` 的 `_ROUTES` 裡，對照表多出的鍵允許。參數名比對：對照表的每個鍵都經任務服務或打包服務的公開入口（`Backend.handle_event_at`）送一個事件，事件的 `pathParameters` 是會記錄被讀取鍵的 dict，處理函式讀取的名稱必須剛好等於路由鍵 `{...}` 裡的名稱。另外用 Go 端同一套逐行規則讀兩支路由檔的 `_ROUTES` 原始碼（每一項寫在一行、值是單純的函式名稱、結尾的 `}` 不縮排），讀到的鍵要和執行時的 `_ROUTES` 依序相同，Go 端讀不懂的寫法在 Backend CI 就會失敗。這個測試擋下只改 Python 的 PR（例如移除或改名對照表的鍵，而模板仍在使用它）；只改模板的 PR 由 `infra/contract/platform/route_tables_test.go` 擋下
- `tests/test_workers.py` — `workers.dispatch` 的類型集合、忽略時印出的 `worker_event_ignored` 紀錄（三種原因、執行 worker 時不印），handler 以 `(event, context)` 被呼叫、漏傳 context 會拋出 `TypeError`，以及 `workers.invoke_sync` 的成功、節流、失敗與 client 設定
- `tests/test_packager_service.py` — 打包服務入口與內部 API：兩個操作的成功結果、各錯誤代號（含任務服務被節流時的 `unavailable`，沒有查快取、沒有建立打包、沒有派送 worker）、`bad_request` 不碰 S3、任務服務執行失敗時不攔截、入口忽略不負責的 worker 事件，並印出剛好一行 `worker_event_ignored`
- `tests/test_package_forwarding.py` — 照片函式轉呼叫打包服務：回應對應（含 `unavailable` 回 503）、識別碼檢查、節流回 503、呼叫失敗只呼叫一次就結束、照片函式沒有 `Event` 呼叫、照片函式收到 `package` 等不負責的 worker 事件時忽略（不寫 S3、不呼叫函式），並印出剛好一行 `worker_event_ignored`
- `tests/test_job_service.py` — 任務服務：入口（`job_service_app.lambda_handler`）的成功結果、各錯誤代號與訊息、`bad_request` 不讀寫 S3 也不呼叫 Lambda、其他例外不攔截；客戶端（`jobs.client`）經 Lambda 替身真的執行任務服務入口，涵蓋成功、三個代號各自還原的例外與欄位、結果形狀不對或代號不認得拋出 `ServiceInvocationError`、環境變數沒設定、節流與函式錯誤
- `tests/test_job_service_writes.py` — 任務服務六個寫入操作（`create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`）：一律經任務服務入口（`job_service_app.lambda_handler`）送請求，S3 與 Lambda 用記憶體替身、時間用固定時鐘。涵蓋只在不存在時建立任務（`jobs.repository.create_job_if_absent` 帶 `IfNoneMatch="*"`、已存在拋出 `ConditionalWriteConflict` 且既有內容不變、其他 S3 錯誤不當成衝突）；提交（新建任務、重送的各種結果與 `next`、`parser`／網址不符的 `conflict`、期限欄位壞掉的 `malformed`、寫入被搶先後重判、持續競爭回 `unavailable`、建立時被別人搶先）；派送結果（各種任務的 `next`、任務不存在、持續競爭）；認領（認領一次、同一個認領代號重送只寫一次、不同代號、逾期排在已認領之前、各種不能認領的任務、認領與逾時結果被搶先）；寫回結果（成功寫回、各種不能寫回的任務、寫入被搶先、連續被搶先時以函式錯誤結束）；`job_result_ignored` 紀錄（`complete`、`fail` 沒有成功時印一行、`not_processing` 另帶 `status`、不受 `DEBUG_MODE` 影響、其他操作的錯誤不印；結果送到前任務已被狀態查詢收斂成 `failed`，紀錄帶 `status: "failed"`）；`job_result_failed` 紀錄（`complete`、`fail` 連續被搶先或遇到 S3 的 `AccessDenied` 這類規則以外的錯誤時，在例外往外拋之前印一行，`job_id` 不是字串時不帶，其他操作的例外不印，這時不印 `job_result_ignored`）；欄位缺少或格式不對回 `bad_request` 且沒有任何 S3 與 Lambda 呼叫；S3 的 `AccessDenied` 這類規則以外的錯誤不攔截
- `tests/test_job_operation_contracts.py` — 共用的寫入操作範例：讀 `contracts/job/operations.json`（路徑 `flow_wiring.SHARED_JOB_OPERATIONS_PATH`），每個範例用全新的替身後端，先保存 `stored`、固定時間在 `now`，經任務服務入口送 `request`，回應（經 JSON 來回）要等於 `response`，保存的任務要等於 `stored_after`（`null` 代表 S3 裡沒有這個任務）；範例名稱不能空白也不能重複；六個寫入操作與五個新錯誤代號加上 `not_found`、`malformed`、`bad_request`（`unavailable` 依設計不放範例，由 `test_job_service_writes.py` 涵蓋）都至少要有一個範例，少了就失敗並列出缺少的名稱；另確認共用任務案例的 `claimed_with_token` 帶著非空的認領代號與請求識別碼
- `tests/test_job_service_packaging.py` — 打包服務經任務服務讀任務：一次打包請求加上它的 worker，任務服務剛好收到兩次 `get_packageable`；任務服務被節流時，打包請求回 503、worker 把打包標成 `failed`（不下載圖片、照常保存打包 log）；任務服務呼叫失敗（函式錯誤、內容不是 JSON 物件、`bad_request`、成功卻沒有 `job`、環境變數沒設定）時，請求以未處理的錯誤結束、worker 把打包標成 `failed`
- `tests/test_regular_job_expiry.py` — 一般任務的期限收斂：狀態查詢（逾期收斂成 `failed`、期限由 `expires_at` 或舊任務的 `created_at` 推算、收斂時保留別人寫入的結果、連續被搶先回 503）、打包（逾期的一般任務直接拒絕、提交後才逾期的打包改成失敗、未逾期的處理中任務照舊拒絕）
- `tests/test_blog_url.py` — `blog_url.normalize_blog_url` 的單元測試：直接呼叫檢查函式。`SharedBlogUrlCasesTests` 讀 `contracts/job/blog_urls.json`（路徑 `flow_wiring.SHARED_BLOG_URL_CASES_PATH`，Python、Go 與 Web 三邊共用），逐筆以 `subTest` 比對回傳值與 `normalized`（`normalized` 是 `null` 時要回 `None`）；共用檔放不下的輸入留在這支測試：不是字串的值、含落單代理字元的字串、超長輸入，以及每個 Unicode 字元放進網址各處都不拋例外、合格的結果只會是正規網址的樣子、函式只有 `value` 一個參數；另確認固定訊息的文字，以及模組只匯入標準函式庫
- `tests/test_extraction_flow.py` — 一般擷取流程（只經 Lambda 入口）：提交網址的檢查（沒帶、`null`、空字串或不是單篇文章的網址回 400，不寫 S3、不派送 worker，訊息是「請貼上單篇 Naver 部落格文章的網址。」；合格的各種寫法照常接受，任務與 worker 事件存的都是正規網址，派送出去的事件交給擷取的也是它；規則本身的案例在 `test_blog_url.py` 與共用案例檔，這裡只留代表性的幾筆與長度邊界）、背景 worker 寫回結果與 log、狀態查詢與未知任務
- `tests/test_extraction_deadline.py` — 擷取 worker 的開始前檢查（已結束或已過完成期限的任務不擷取、不寫任何 S3 物件，前一次執行的 log 不變，印一行 `extraction_skipped`）、網址檢查（網址不合格時不清理、不啟動瀏覽器、不擷取，先保存 log 再把任務標成 `failed`，印一行 `extraction_rejected`，保存的 log 與 worker 自己印的 debug 輸出都不含被拒絕的網址，S3 寫入失敗後在完成期限前重送同一事件會補完拒絕；排在開始前檢查之後，已結束或已過期的任務照舊只印 `extraction_skipped`；合格的網址不論是桌面版、手機版、大寫的手機版 scheme 與主機、手機版的 PostView 寫法或前後帶空白，交給擷取、讓瀏覽器第一個開啟的都是桌面版的正規網址；部落格首頁這類不是單篇文章的網址也被拒絕）與背景計時（擷取卡住時到完成期限就把任務標成 `failed`，之後擷取才回傳的結果不改任務；計時長度以替身檢查，另用真的計時器跑一次；逾時處理還在停止瀏覽器時，worker 等它做完才返回）
- `tests/test_browser_cleanup.py` — 瀏覽器每條路徑都只關閉一次、專用目錄與 `TMPDIR` 的切換與還原、driver 啟動當下 `RLIMIT_CORE` 的 soft limit 是 0 且結束後還原、清理留下的檔案與行程、`core.` 檔案只在 Lambda 裡刪除、Lambda 以外不停止行程、`extraction_resources` 紀錄（start 在前、end 在後，欄位齊全）
- `tests/test_flow_fakes_lambda.py` — 流程測試替身本身的行為：Lambda 替身的同步呼叫（含 `function_name` 只影響指定函式的節流與回傳內容）、替身接到後端的真實流向、`flow_wiring` 的入口分派、任務服務的處理函式用自己的 log 清單（不清掉呼叫端的紀錄）

## 路由架構

### 路由分派流程（`src/app.py:lambda_handler`）

1. **清空 log list**：以 `helper.clear_logs()` 清空 log list，在記下任何紀錄（例如 `Event:`）之前執行。所有事件都會經過這一步：API 請求、CORS preflight、找不到路由、請求內容格式錯誤、背景 worker 事件。打包服務函式的入口 `packager_app.lambda_handler` 與任務服務函式的入口 `job_service_app.lambda_handler` 也一樣，第一步先清空。
2. **非同步 worker**：event 含 `_async_worker` 標記 → 交給 `workers.dispatch(event, WORKER_TYPES, context)`（連同這次呼叫的 Lambda context 一起交給 worker），依 `_worker_type` 執行註冊的 worker，但只執行 `WORKER_TYPES` 裡的類型（目前只有 `photos`；沒帶時當成 `photos`，不在 `WORKER_TYPES` 裡或不認得的類型忽略並印出 `worker_event_ignored` 紀錄，包括 `package`）。這一步不檢查請求內容。打包服務函式的入口 `packager_app.lambda_handler` 與任務服務函式的入口 `job_service_app.lambda_handler` 流程不同，不用 `@route` 查路由，見下方「服務入口的事件分流」
3. **CORS preflight**（`OPTIONS`）：直接回傳 preflight 回應，不檢查請求內容。
4. **查路由**：以 `router.find_handler(path, method)` 查找 `@route` 註冊的 handler，只查找、不執行（執行由 `app.py` 負責）。path 來自 API Gateway v2 event 的 `rawPath`（自動移除 stage 前綴），method 由 `extract_route_info` 取出。找不到回 HTTP 404 `{"error": "未知的路徑: <path>"}`，這時不解析請求內容。
5. **解析並檢查請求內容**：只有找到路由才做，由 `request_body.read_request_body` 負責（原本寫在 `app.py`，現在抽到 `src/request_body.py`，照片函式與打包服務的 `POST /api/packages` 共用）。沒有 body（`body` 欄位缺少或為 `None`）或 body 是空字串時，視同空物件 `{}`，照各 action 原本的規則處理；文字 `null` 不算沒有 body，依下面第三點回 400。body 是字串時以 `request_body` 內的 `_parse_json_object` 嚴格解析，解析後再由 `_contains_unencodable_text` 檢查字串編碼。以下任一情況回 HTTP 400，訊息固定為 `請求內容格式錯誤，請檢查輸入後再試一次。`（常數 `request_body.MALFORMED_BODY_MESSAGE`），訊息不帶回請求裡的任何文字：
   - 不是合法 JSON（包括 JSON 解析器自己拒絕的過深巢狀，即 `RecursionError`）；`isBase64Encoded` 為真的 base64 文字不會解碼，當成一般文字解析，因此也算不合法
   - 含 `NaN`、`Infinity`、`-Infinity`，或溢位成無限大的數字（例如 `1e400`）
   - 解析結果不是 JSON 物件（例如陣列、字串、數字、`null`）
   - 有任何字串（物件的值、鍵、陣列元素，任何深度）無法以 UTF-8 嚴格編碼，也就是含落單的代理字元（例如 JSON 跳脫 `\ud800`）；成對的跳脫（例如 `\ud83d\ude00`，合起來是 😀）照常接受

   這個 400 優先於各 action 自己的回應（例如 `未知的 action`、`缺少 blog_url 參數`）。回這個 400 時不讀寫 S3、不呼叫任何 Lambda（打包服務也不呼叫），這次請求也不建立 AWS client（`storage/s3.py` 的 S3 client 在模組載入時就建好，與請求無關）。
6. **呼叫 handler**：以 `handler(body=..., event=..., context=...)` 呼叫路由的 handler；handler 之後的錯誤照舊往外拋，不在這裡攔截。

### 服務入口的事件分流（任務服務與打包服務）

任務服務與打包服務的入口收到的事件有三種來源：API Gateway 的 HTTP 請求、其他函式的同步呼叫（內部請求），以及打包服務自己排進佇列的背景 worker 事件。入口以事件的形狀分流，不用 `@route`：

1. **清空 log list**：每次呼叫一開始先 `helper.clear_logs()`，三種事件都一樣。
2. **背景 worker 事件**（只有打包服務）：事件含 `_async_worker` 標記（不管值是什麼）→ 交給 `workers.dispatch`，只執行 `package`。這一步排在 HTTP 判斷之前，所以帶 `_async_worker` 的事件不會被當成 HTTP 請求。
3. **HTTP 請求**：`router.is_http_api_event(event)` 為真（事件是 dict、`requestContext` 是 dict、其中的 `http` 也是 dict）→ 任務服務交給 `routes.jobs.handle_http_event`，打包服務交給 `routes.packages.handle_http_event`，回傳 API Gateway 回應 dict。內部請求與 worker 事件都沒有 `requestContext`，所以不會被判成 HTTP 請求；HTTP 請求也不會走到內部 API 的 `bad_request`。
4. **內部請求**：其餘事件照舊交給內部 API，任務服務是 `jobs.api.handle_request`（`{"op": "get" | "get_packageable" | "create" | "confirm_dispatch" | "reject_dispatch" | "claim" | "complete" | "fail", ...}`，`complete` 與 `fail` 是非同步呼叫送來的），打包服務是 `packager.api.handle_request`（`{"op": "request_package" | "get_package", ...}`）。

服務的路由以 API Gateway 事件的 `routeKey`（例如 `GET /api/jobs/{job_id}`）查該路由模組的 `_ROUTES` 對照表，識別碼由 `router.path_parameter(event, name)` 從 `pathParameters` 取得（只接受非空字串，缺少就回 400「缺少 job_id 參數」或「缺少 package_id 參數」）。找不到對照時回 404「未知的路徑: <path>」，並以 `helper.log_event` 印出 `{"event": "http_route_unknown", "route_key": ...}`：API Gateway 只會送模板設定的路由，出現這筆紀錄代表模板與程式的路由名稱對不上；4xx 不進錯誤監控，這筆紀錄是唯一的線索，要用 CloudWatch Logs Insights 以 `event = "http_route_unknown"` 在對應函式的日誌群組查詢。

`POST /api/packages` 的請求內容用與照片函式相同的嚴格檢查（上面第 5 步的 `request_body.read_request_body`），不合格回 400「請求內容格式錯誤，請檢查輸入後再試一次。」，之後才檢查 `job_id`；兩條 GET 路由不讀請求內容。

### API Routes

| 路徑 | 方法 | 回應的函式 | 說明 | 模式 |
| --- | --- | --- | --- | --- |
| `/api/photos` | POST | 照片函式 | 圖片擷取（action: download/status）與圖片打包（action: package/package_status） | 非同步 + Polling |
| `/api/jobs/{job_id}` | GET | 任務服務 | 查詢任務進度，對應 `/api/photos` 的 `status`；回應帶 `Cache-Control: no-store` | Polling |
| `/api/packages` | POST | 打包服務 | 建立打包，對應 `package`；請求內容 `{"job_id": ..., "indices": [...]}`，`indices` 可省略 | 非同步 + Polling |
| `/api/packages/{package_id}` | GET | 打包服務 | 查詢打包進度，對應 `package_status`；回應帶 `Cache-Control: no-store` | Polling |

後三條路由的 API Gateway 設定隨平台 1.3.0 於 2026-12-16 上線；舊的 action 照常可用，Web 1.9.0 起使用這三條新路由，舊 action 只剩 1.8.2 以前的舊頁面使用，到 #69 下架。

### 新增路由方式

先決定路由屬於哪支函式。`src/routes/__init__.py` 不匯入任何子模組，所以新增路由模組不必改它；每個入口自己匯入需要的路由模組，且三個入口各自只能載入一份允許清單裡的 `routes` 模組（見「模組依賴方向」）。

- **照片函式的路由**（`@route` 登記，用 `rawPath` + method 比對）：
  1. 建立 `src/routes/new_feature.py`，以 `@route("/api/path", method="METHOD")` 裝飾 handler
  2. 在 `src/app.py` 匯入新模組（像 `import routes.photos`），匯入時才會觸發 `@route` 登記；漏掉匯入，路由查不到而回 404
  3. 把新模組加進 `tests/test_architecture_boundaries.py` 的 `PHOTO_ALLOWED_ROUTE_MODULES`（新增的路由模組預設不會被任何入口載入，不加測試會失敗），也要確認它沒有匯入照片函式不能載入的模組（`packager.worker`、`packager.service`）
- **服務的路由**（任務服務的 `routes/jobs.py`、打包服務的 `routes/packages.py`；用 API Gateway 事件的 `routeKey` 比對）：
  1. 在該模組的 `_ROUTES` 對照表加一筆，鍵是 `routeKey`（例如 `"GET /api/jobs/{job_id}"`，和模板的路由名稱逐字相同），值是處理函式 `(event, context) -> 回應 dict`；識別碼用 `router.path_parameter` 取
  2. 同步 `infra/platform/api-gateway.yaml`：加上同一個 `routeKey` 的路由、整合與呼叫權限（SourceArn 路徑裡的 `{...}` 換成 `*`）。兩邊的路由名稱對不上時，API Gateway 送來的請求會落入未知路由，回 404 並印出 `http_route_unknown`。模板中接到任務服務或打包服務的路由，路由鍵都必須在對照表裡，處理函式從 `pathParameters` 讀取的名稱，也要和路由鍵 `{...}` 裡的名稱一致；路由鍵由 `tests/test_route_table_template.py`（Backend CI）與 `infra/contract/platform/route_tables_test.go`（Platform CI、Infra CI）各檢查一邊，路徑參數名只由前者檢查。比對是單向的，對照表可以先有模板還沒用到的鍵，所以先合併後端、再合併平台；順序反過來時，平台 PR 會被合約測試擋下。移除路由時順序相反：先合併平台 PR 拿掉路由（bump `infra/platform/VERSION`），確認 Platform CD 成功、`platform-v<新版號>` 的 tag 已建立，再合併後端 PR 移除對照表的鍵。兩個比對測試只檢查 main 上的檔案，擋得住合併順序，擋不住部署順序：平台 PR 沒有 bump 版號或 Platform CD 失敗時，正式環境的 API Gateway 仍有這條路由，後端先拿掉鍵就會讓它回 404，所以要自己確認平台已部署
  3. 兩個 PR 依序上線：先後端、後平台（見「部署」）
  4. 新增全新的路由模組（不是在既有模組加一筆）時，要在對應的入口匯入，並把它加進該入口的允許清單（`tests/test_architecture_boundaries.py` 的 `JOB_SERVICE_ALLOWED_ROUTE_MODULES` 或 `PACKAGER_ALLOWED_ROUTE_MODULES`）；它只能由 `routes/` 底下的模組與三個入口匯入，要組 HTTP 回應就用 `response_builder.build_response`（只有 `routes/` 底下的模組與 `app.py` 可以匯入它）

新增背景 worker：以 `@worker("<類型>")` 註冊，並在要執行它的入口（`src/app.py` 或 `src/packager_app.py`）匯入該模組，再把類型加進那個入口的 `WORKER_TYPES`。兩件事都要做：沒匯入就不會註冊，類型不在入口的 `WORKER_TYPES` 裡就不會執行，兩種情況背景事件都不會執行，但會印出 `worker_event_ignored` 紀錄（`WORKER_TYPES` 裡有、卻沒匯入是 `not_registered`，類型不在 `WORKER_TYPES` 裡是 `not_accepted`），可以查日誌確認。

### `/api/photos` 核心流程（非同步 + Polling）

1. **提交**（`action: "download"`）：先檢查 `blog_url`（缺少或不合格回 400，這時不建立任務，規則見「路由層」的 `routes/photos.py` 與「共用基礎設施」的 `src/blog_url.py`）→ 建立任務（`jobs.service.create`，任務文件的 `blog_url` 是正規網址，並含 `expires_at`：建立時間加 300 秒）→ Lambda 非同步自呼叫（`_worker_type: "photos"`）→ 回傳 HTTP 202 + `job_id`
2. **背景執行**（`extraction/naver.py`）：開始前檢查（略過時只印 `extraction_skipped`，不寫 S3）→ 網址檢查與正規化（不合格時任務標成 `failed`、印 `extraction_rejected`，不啟動瀏覽器）→ `start` 清理 → 啟動背景計時 → Playwright Chromium 擷取圖片 → 結果寫回 S3 → 等已開始的逾時處理 → `end` 清理 → debug log 寫入 S3（細節見上方「擷取」段落，這裡不重複）
   - 開啟 worker 交來的正規網址（一律是桌面版主機，`download_images_from_naver_blog` 不再用字串取代改寫網址；手機版與大小寫不同的寫法，在提交入口與 worker 的檢查時就已整理成正規網址）
   - 進入 `mainFrame` iframe → 定位 `img.se-image-resource.egjs-visible`
   - 直接從元素的 `data-lazy-src`（優先）或 `src` 屬性提取縮圖 URL
   - 替換 `?type=` 參數為 `w3840` 取得最高解析度原圖
   - 去重 → 按檔名編號遞增排序
   - debug log 儲存至 S3（`jobs/{job_id}/{job_id}_logs.json`）
3. **輪詢**（`action: "status"`）：以 `job_id` 查詢任務（`jobs.service.get`）→ 逾期的處理中任務先收斂成 `failed`（HTTP 500，`result.errors` 是「照片擷取逾時，請重新提交文章。」）→ 回傳任務狀態與結果。新路由 `GET /api/jobs/{job_id}`（任務服務函式回應，平台 1.3.0 起）經 `routes/job_responses.py` 走同一段規則，狀態碼與回應內容相同，只多一個 `Cache-Control: no-store`

### `/api/photos` 圖片打包流程（Web 端下載用）

瀏覽器因 CORS 限制無法直接從 Naver CDN `fetch()` 圖片。後端提供打包服務，將圖片下載、打包為 ZIP 後上傳 S3，回傳 pre-signed URL 供瀏覽器下載。Web 1.9.0 起改用下面的新路由，舊路徑 `/api/photos` 的 `package`、`package_status` 兩個 action 仍可用，只剩 1.8.2 以前的舊頁面使用，到 #69 下架。不論走哪條路徑，打包的入口邏輯與打包 worker 都在打包服務函式（`<stack 名稱>-python-packager`）執行；走舊路徑時，照片函式只負責檢查識別碼、同步呼叫打包服務，並把結果轉成 HTTP 回應；打包服務讀任務時，再同步呼叫任務服務函式（`<stack 名稱>-python-jobs`），不直接碰 `jobs/`。一次 `package` 請求在呼叫任務服務的期間，同時佔 3 個 Lambda 並行名額（照片函式、打包服務、任務服務）。

新路由 `POST /api/packages` 與 `GET /api/packages/{package_id}`（平台 1.3.0 起）由 API Gateway 直接接到打包服務函式，不經照片函式：`routes/packages.py` 在打包服務自己的行程直接呼叫 `packager.api.handle_request`，所以下面的提交、背景執行、輪詢三步與舊 action 一模一樣（狀態碼、回應內容、建立或重用打包與派送 worker 的次數都相同），只是少了照片函式這一跳：`POST /api/packages` 在呼叫任務服務的期間佔 2 個並行名額（打包服務、任務服務）。回應路由的函式本身（`GET /api/jobs/{job_id}` 是任務服務，另外兩條是打包服務）沒有並行名額時，錯誤由 API Gateway 回應，程式不會執行；2026-12-16 在測試環境把任務服務與打包服務的保留並行數暫時設成 0 實測：三條路由都回 HTTP 503 `{"message":"Service Unavailable"}`，並帶 `access-control-allow-origin`，瀏覽器讀得到狀態碼；Web 1.9.0 的 GET 查詢最多送 3 次（兩條 GET 共用同一段重送，實測任務輪詢送了 3 次）、`POST /api/packages` 只送一次，之後都顯示「伺服器暫時無法使用，請稍後再試」（`errorServerUnavailable`），不是舊路徑的「打包服務忙碌中，請稍後再試。」。照片函式那一段（檢查識別碼、`packager.client` 同步呼叫）只屬於舊 action。

1. **提交**（`action: "package"`）：
   - 照片函式：`routes/photos.py` 先檢查 `job_id`（缺少、空字串或不是字串回 400，不呼叫打包服務），再經 `packager.client.request_package` 以 `workers.invoke_sync` 同步呼叫打包服務（只試一次、不重試）
   - 打包服務（`packager/api.py` → `packager.service.request_package`）：驗證 indices（格式錯誤回 `invalid`）→ `jobs.client.get_packageable`（同步呼叫任務服務函式，由它把逾期的處理中任務先收斂成 `failed`，再判斷能不能打包；所有任務都需已完成，否則還原成 `JobNotReadyError`，回 `not_ready` 並帶 `packager.service.rejection_message` 的訊息，不查快取、不建立打包、不派送 worker；任務服務被節流時回 `unavailable`，同樣不查快取、不建立打包、不派送 worker）→ 計算 cache key（SHA-256(job_id + indices)）→ 命中時回 `cached: true` 並帶新產生的 download_url；未命中時建立打包文件與快取索引，並由打包服務以自己的函式 ARN 派送 worker（`_worker_type: "package"`），回 `cached: false`
   - 照片函式依結果回應：快取命中 HTTP 200；新建立 HTTP 202 + `package_id`；錯誤代號依 `routes/package_responses.py` 的 `PACKAGE_ERROR_STATUS_CODES` 對應成 400／404／409／500／503（對應表見上方「打包服務」，`unavailable` 是 503）；打包服務沒有並行名額、呼叫被 Lambda 拒絕時，以及打包服務回報任務服務沒有並行名額（`unavailable`）時，都回 503 與「打包服務忙碌中，請稍後再試。」，使用者看到的是同一種忙碌回應。`bad_request`、不認得的代號、函式錯誤、回傳的內容不是 JSON 物件或形狀不對，都拋出 `workers.ServiceInvocationError`，讓照片函式以未處理的錯誤結束（API 回 500），不把內部訊息回給使用者
2. **背景執行**（`packager/worker.py`，在打包服務函式執行）：`fetcher.download_images` 以 `httpx.AsyncClient` 併發下載圖片至暫存目錄 → `archive.write_zip` 打包 → `repository.upload_zip` 上傳至 S3 `packages/{package_id}/images.zip` → `repository.update_package` 更新打包狀態（file_count、file_size、download_url）
   - 取任務：worker 開始時再經 `jobs.client.get_packageable` 向任務服務讀一次任務，下載用的 `result.image_urls` 與 `image_host_blocked` 紀錄的 `parser` 都來自它回傳的任務文件
   - 任務未完成：worker 讀到未完成的任務時，以和入口相同的訊息（`rejection_message`）把打包標成 `failed`，不下載任何圖片
   - 任務服務被節流（沒有並行名額）：把打包標成 `failed`，錯誤是「打包服務忙碌中，請稍後再試。」，不下載任何圖片，也不讓例外往外拋（交給 Lambda 重試的話，重試都失敗後事件會被丟棄，打包文件又沒有期限與收斂機制，會一直停在 `processing`）；快取只重用 `completed` 的打包，所以使用者重新打包會建立新的打包。任務服務的其他失敗（執行失敗、回傳內容不對、呼叫被拒絕、`JOB_SERVICE_FUNCTION_NAME` 沒設定）同樣把打包標成 `failed`、不下載圖片、不往外拋，但錯誤是固定訊息「暫時無法讀取任務資料，請稍後再試。」：例外的說明可能帶函式名稱、任務服務的呼叫堆疊，呼叫權限有問題時還有帳號 ID 與角色 ARN，所以只寫進打包 log（例外類別與說明），不放進給使用者看的打包文件
   - 圖片主機檢查（所有任務，一般與 AI 任務一視同仁）：只向 `IMAGE_HOSTS` 核准主機的 HTTPS 網址發請求，不帶帳密、不帶連接埠；轉址逐跳檢查，最多 4 次（`IMAGE_MAX_REDIRECTS`）。被擋的照片算下載失敗，部分失敗照常完成
   - `IMAGE_HOSTS` 缺少或不合法（空白、重複，或含三個核准主機以外的主機）：打包標成 `failed`，不發出任何下載請求
   - 被擋時以 `helper.log_event` 印出一行 JSON：`{"event": "image_host_blocked", "package_id", "job_id", "parser": "ai"|"regular", "stage": "url"|"redirect", "scheme", "host"}`，不受 `DEBUG_MODE` 影響，同一筆也寫進打包 log（多一個 `timestamp`）；可用 CloudWatch Logs Insights 以 `event = "image_host_blocked"` 篩選。**這筆紀錄寫在打包服務函式的日誌群組 `/aws/lambda/<stack 名稱>-python-packager`，不在照片函式的日誌群組**，查詢時要選打包服務的日誌群組
   - 部落客嵌入的外部網站圖片（例如 `www.revu.net` 的業配聲明圖）依設計被擋，不會出現在 ZIP
   - 打包 log：不論完成或失敗，worker 結束時都把這次的紀錄存到 `packages/{package_id}/{package_id}_logs.json`（內容是 `{"package_id", "logs"}`）。存不進 S3 時不讓 worker 失敗（否則 Lambda 會重試，把整個打包重做一遍），改以 `helper.log_event` 印出一行 `{"event": "package_log_not_saved", "package_id", "error_type"}`（`error_type` 是例外的類別名稱，不含錯誤訊息），不受 `DEBUG_MODE` 影響；這筆紀錄同樣寫在打包服務函式的日誌群組，可用 CloudWatch Logs Insights 以 `event = "package_log_not_saved"` 查詢
3. **輪詢**（`action: "package_status"`）：照片函式先檢查 `package_id`（缺少、空字串或不是字串回 400），再經 `packager.client.get_package` 呼叫打包服務；打包服務以 `package_id` 查詢打包文件（`packager.service.get_status`）→ 照片函式回傳打包狀態，completed 時附上新產生的 pre-signed URL（有效期 1 小時）；打包不存在回 404，打包服務被節流回 503（Web 1.9.0 起以 `GET /api/packages/{package_id}` 輪詢，遇到 503 會自動重試；舊頁面對唯讀的 action 也會），failed 回 500 並附上 `error`

## 開發慣例

- Python 版本：3.12，寫在 `.python-version`；本機、CI 與 Lambda 映像（基底 `mcr.microsoft.com/playwright/python:v1.65.3-noble`）用同一個次版本。
- 依賴一律以 uv 管理：宣告在 `pyproject.toml`（正式依賴在 `[project].dependencies`，ruff 在 `dev` 群組），鎖定版本在 `uv.lock`，不要用 pip 或 `requirements.txt`；uv 本身的版本寫在 `[tool.uv] required-version`。
- 改了依賴就執行 `uv lock` 重新鎖定，並把 `uv.lock` 一起 commit；CI 以 `uv sync --locked` 安裝，`uv.lock` 過期會直接失敗。
- 升級 Playwright 時，`pyproject.toml` 的 `playwright==X.Y.Z` 與 Dockerfile 基底映像的 `vX.Y.Z-noble` 要一起改；uv 版本（`required-version` 與 Dockerfile 的 uv 映像）、Python 版本（`.python-version`、`requires-python`、ruff 的 `target-version` 與 Dockerfile 的 `UV_PYTHON`）同理，`tests/test_build_config_dockerfile.py` 與 `tests/test_build_config_versions.py` 會檢查這幾處是否一致。Dockerfile 的基底映像與 uv 映像都以 `tag@sha256:<digest>` 固定（tag 可被重新指向，digest 鎖定確切內容，映像才能重現），升級時 digest 要一起改，以 `docker buildx imagetools inspect <映像:tag>` 查多架構 index 的 Digest（不是單一架構的）；`tests/test_build_config_dockerfile.py` 會檢查兩處都帶 digest。
- 常用指令（在 `apps/backend` 執行）：

  ```bash
  uv sync --locked                                                      # 安裝鎖定的依賴與 dev 群組（含 ruff）
  PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests  # 單元測試
  uv run --no-sync ruff check .                                         # lint（要自動修正安全問題就加 --fix）
  uv run --no-sync ruff format --check .                                # 格式檢查（要直接排版就拿掉 --check）
  ```

- Linter：Ruff，設定於 `pyproject.toml`（src 路徑已配置為 `src/`，`target-version` 為 `py312`）。
- 命名規則：新寫或修改的函式、類別、常數、變數、參數與欄位名稱**不縮寫**（不用 `op`、`req`、`resp`、`cfg` 這類，改用完整單字，例如 `operation`、`request`、`response`、`config`）；任務服務請求的 `op` 欄位是既有的介面名稱（Python 與 Go 都照這個名稱收送），保留。同一個概念在 Python 與 Go 用同一個名稱：任務服務的操作名稱、錯誤代號與下一步由 `apps/backend/src/data_models.py` 的 `JobServiceOperation`、`JobServiceErrorCode`、`JobSubmissionNext` 定義，Go 沿用相同的名稱（例如 `JobServiceOperationCreate`、`JobServiceErrorCodeNotFound`、`JobSubmissionNextDispatch`），新增或改名時兩邊一起改。Python 這邊只規範新寫或修改的程式，不為了改名去動既有的程式。寫法和 `apps/backend-go/README.md` 的「工具鏈與本機驗證」、`apps/backend-go/CLAUDE.md` 的「命名規則」一致。
