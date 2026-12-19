## Context

#69（路由切換 C）拆成 01～06 六個依序上線的 change，這是最後一個。01、02 讓任務服務能接一般任務，03～05 上線後的狀態：

- **03**：擷取 worker 經任務服務認領任務、寫回結果、存擷取 log，不再讀寫 `jobs/`。
- **04**（Python 3.0.0）：`POST /api/photos` 在照片函式只做轉送，打包 action 下架，照片函式不再呼叫打包服務；`packager.client` 已刪除。
- **05**（平台 1.3.1）：API Gateway 的 `POST /api/photos` 直接接任務服務，平台不再匯入 `<環境>-PythonFunctionArn`。
- **3.0.1**（`fix-regular-dispatch-and-debug-logs`，Python patch）：照片函式入口每次呼叫清空收集的紀錄後，先以 `helper.debug_print` 記一行事件摘要（`app._describe_event`，以「事件摘要：」開頭，不記本文、標頭、`requestContext` 的其他欄位與網址）；`request_body.read_request_body` 不記請求內容；`dispatch_failure` 改由 `jobs/submission.py` 印。

05 與 3.0.1 都已在測試與正式環境上線。平台 1.3.1 的部署（2026-12-18，UTC）：正式的 `prod-api-gateway` 由 Platform CD run 50351622673 套用，測試的 `test-api-gateway` 由 Deploy Test run 50351609228 套用。

**現況**（2026-12-17 依當時的程式與 04 的 design 盤點，2026-12-19 依 3.0.1 與 05 上線後的程式再核對）：

- **照片函式的入口** `app.lambda_handler`：
  - 先清空收集的紀錄，再以 `helper.debug_print(_describe_event(event))` 記一行事件摘要；摘要判斷 HTTP 事件用 `router.is_http_api_event`。
  - `_async_worker` 事件交給 `workers.dispatch`。
  - 其他事件以 `router.extract_route_info` 與 `router.find_handler` 找處理函式（只剩 `routes/photos.py` 的轉送），找不到回 404，`OPTIONS` 回 CORS preflight。
  - `extract_route_info` 遇到字串事件或 `requestContext` 不是物件時會拋錯（#116）。
- **照片函式的設定**（`infra/photo-resources.yaml`）：
  - 受管政策 `PythonPolicy` 有 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`，03 另加了呼叫任務服務的 `LambdaJobServiceInvoke`。
  - 環境變數有 `S3_BUCKET_NAME`、`DEBUG_MODE`、`PACKAGER_FUNCTION_NAME`（04 沒有移除，2026-12-19 確認仍在）、`JOB_SERVICE_FUNCTION_NAME`（03 加的）。
  - 輸出匯出 `<環境>-PythonFunctionArn`。
  - 這些權限與設定在 05 之後都沒有使用者：worker 經任務服務讀寫，派送由任務服務負責，轉送的路由已切走。
- **打包服務的入口** `packager_app.lambda_handler`：
  - HTTP 事件交給 `routes.packages`。
  - `_async_worker` 事件交給 `workers.dispatch`。
  - 其他事件交給 `packager.api.handle_request`（`request_package`、`get_package`，以前由照片函式經 `packager.client` 同步呼叫）。
  - `routes.packages` 也經 `packager.api.handle_request` 的 `{"op": ...}` 信封呼叫打包規則，再由 `routes.package_responses` 把錯誤代號轉成 HTTP 回應。#67 這樣寫是為了讓過渡期新舊兩條打包路徑的回應一定相同。
- **回應模組**：
  - `routes.job_responses` 只剩 `routes.jobs` 使用（照片函式的 `status` action 在 04 移除）。
  - `routes.package_responses` 只剩 `routes.packages` 使用。
- **未知路由**：`routes.jobs.handle_http_event` 與 `routes.packages.handle_http_event` 各有一份相同的處理：查路由表、找不到就印 `http_route_unknown` 並回 404。
- **`storage.s3`**：沒有 `S3_BUCKET_NAME` 時預設用正式儲存桶的名稱 `naver-blog-download-jobs`。照片函式拿掉這個變數後，若仍匯入 `storage` 並讀寫 S3，就會指向正式儲存桶的名稱。

## Goals / Non-Goals

**Goals:**

- 照片函式只跑擷取 worker：入口不再查路由；權限只剩呼叫任務服務；沒有 S3 設定；不匯出 ARN。
- 修好 #116：`extract_route_info` 遇到任何形狀的事件都不拋錯；照片函式也不再呼叫它。
- 收掉 #67 留下的過渡結構：
  - 打包服務的內部請求與 `packager.api` 信封。
  - 兩個回應模組。
  - 重複的未知路由處理。
  - 兩個匯出過時的 `Description`。
- Python patch 3.0.1 → 3.0.2，沒有任何對外行為改變：Web、Go、平台都不用動。
- 保留 3.0.1 的事件摘要：照片函式每次呼叫仍先記一行不含請求內容的摘要，被忽略的事件也一樣。
- 在 #69 留言列出任務服務讀取操作目前的呼叫者（#69 的交接事項）。
- 程式註解與文件不再寫照片函式轉送，並處理 #81 留給 06 的說明修正（見「版號、回復與文件」）。

**Non-Goals:**

- **記憶體用完的根本解法**：#125，不在這一步。
- **刪除任務服務的讀取操作**：交給另開的 issue，避免這一步多一個任務服務的介面變更。
- **#140**（手機版網址轉桌面版依主機判斷）：01 改用三邊共用的網址規則時已修正並關閉，這一步不再處理。
- **平台的已知匯出清單**：05 已讓 `PythonFunctionArn` 不再算已知匯出，這一步不改平台。
- **照片函式的記憶體與逾時**：不調整。演練記錄 Init Duration 與 Max Memory Used，供 #125 參考。
- **#81 的其他項目**：`infra/platform/api-gateway.yaml` 檔頭的「既有的 Python 路由」（第 5 條）要改平台模板，就得 bump 平台版號，留給下一次平台變更；第 1、2、4、7、8、10、11 條留在 #81。

## Decisions

### 照片函式只把 worker 事件交給 workers.dispatch，其他事件一律忽略

`app.lambda_handler` 清空紀錄後，先以 `helper.debug_print` 記一行事件摘要（3.0.1 的 `_describe_event`，文字不變），再分流：只處理帶 `_async_worker` 的物件；其他事件印一行 `{"event": "event_ignored", "reason": "not_a_worker_event"}`，回傳 `None`。

- **為什麼不回 404**：回 HTTP 回應要匯入 `router` 與 `response_builder`，照片函式就又帶著路由相關的程式。照片函式不會再收到 API Gateway 的事件：
  - 05 已把路由切走。
  - 這一步拿掉 `PythonFunctionArn` 匯出之後，任何想把路由接回照片函式的平台模板都會在 CloudFormation 匯入時失敗，不會部署成功。
- **為什麼要印一行**：直接呼叫或設定錯誤時，這一行是線索。`event_ignored` 以 `helper.log_event` 印出，不論 `DEBUG_MODE` 都會留在 CloudWatch；事件摘要只在 `DEBUG_MODE` 開啟時印出（正式環境目前開著）。內容不含事件本身，因為事件可能帶使用者的網址。
- **事件摘要保留**：3.0.1 為 #143 加的摘要只記方法、路徑、worker 類型與識別碼，不記請求內容，和 `event_ignored` 一起看就知道收到了什麼，所以 `event_ignored` 不必再記事件。
- **摘要不再借用 `router`**：`_describe_event` 目前用 `router.is_http_api_event` 判斷 HTTP 事件。這一步 `router` 會加上 `answer_by_route_key`，因而匯入 `response_builder` 與 `helper`；照片函式的匯入鏈不能含 `router`，所以 `app.py` 改用自己的判斷，條件和 `is_http_api_event` 相同（事件、`requestContext`、`http` 三層都是 dict），摘要的文字一字不變。
  - **替代方案**：把 `is_http_api_event` 搬到新模組讓三方共用。不採用：只為一個三行的判斷多一個模組，任務服務與打包服務還要跟著改匯入。
- **#116**：照片函式不再呼叫 `extract_route_info`，字串事件與 `requestContext` 不是物件的事件都只會被忽略。`extract_route_info` 本身也改成先確認每一層都是物件，否則回 `("", "")`，任務服務與打包服務日後誤用時也不會拋錯。

刪除：

- `routes/photos.py`。
- `router.route`、`router.find_handler` 與它們的登記表。
- `app.py` 的路由查找與 CORS preflight 分支。
- `tests/test_photo_submission_forward.py`。

`router` 只留給任務服務與打包服務使用。

### 打包路由直接呼叫打包規則，打包服務忽略內部請求

`routes.packages` 直接呼叫 `packager.service.request_package` 與 `packager.service.get_status`，在同一個模組把例外轉成 HTTP 回應：

| 打包規則的結果 | HTTP 回應 |
| --- | --- |
| `request_package` 成功，`cached` 為 false | 202，`package_id`、`status: "processing"` |
| `request_package` 成功，`cached` 為 true | 200，`package_id`、`status`、`download_url`、`file_count`、`file_size` |
| `service.InvalidIndicesError` | 400「照片選擇格式錯誤，請重新選擇照片後再試一次。」 |
| `JobNotFoundError` | 404「任務不存在」 |
| `JobNotReadyError` | 409，`service.rejection_message` 的說明 |
| `MalformedJobError` | 500「AI 任務資料格式錯誤，無法打包。」 |
| `ServiceThrottledError` | 503「打包服務忙碌中，請稍後再試。」 |
| `get_status` 成功 | 依狀態回 200 或 500（與現在相同） |
| `service.PackageNotFoundError` | 404「打包任務不存在」 |

- 回應內容與現在一字不差，由 04 已改成直接打路由的測試看守（`tests/test_resource_routes.py` 的打包路由表、`tests/test_packager_service.py` 改寫後的情境）。
- `packager_app.lambda_handler` 只處理 HTTP 事件與 `_async_worker` 事件，其他事件（含帶 `op` 的物件）印 `{"event": "event_ignored", "reason": "unsupported_event"}`，回傳 `None`。改成忽略而不是回 `bad_request`：已經沒有呼叫者會讀這個回應，忽略讓入口和照片函式的寫法一致。
- 刪除 `packager/api.py`、`routes/package_responses.py`，以及沒有使用者之後的 `data_models.PackagerOperation`、`PackagerErrorCode`。
- **測試改寫**：`tests/test_packager_service.py` 對 `request_package`、`get_package` 的情境，改成經 `POST /api/packages`、`GET /api/packages/{package_id}` 驗證同樣的結果；「無法辨識的請求」改成驗證忽略。`tests/test_invocation_log_scope.py` 的打包服務情境改用路由。

**路由呼叫規則的統一原則**（#69 要求「任務路由直接呼叫 `jobs.service`、打包路由經內部 API」收成一種寫法）：路由模組一律直接呼叫規則；只有請求欄位檢查寫在內部 API 裡、而且內部 API 還有其他呼叫者的操作，才經內部 API。這一步之後只剩任務服務的 `POST /api/photos` 經內部 API：路由呼叫 02 的 `jobs.submission.submit_regular_job`，由它經 `jobs.api.handle_request` 呼叫 `create` 與 `reject_dispatch`。`create` 的欄位檢查只寫在 `jobs/api.py`，Go 也經同一段檢查（02 的決策），改成直接呼叫 `jobs.service` 會讓檢查分成兩份。打包的內部 API 沒有其他呼叫者，所以直接呼叫規則。

- **不變條件**：每個操作的欄位檢查只有一份，路由走哪個入口取決於那份檢查放在哪裡。
- **移除條件**：Go 不再直接呼叫 `create`，或 `create` 的欄位檢查搬進規則層時，`jobs.submission` 改成直接呼叫 `jobs.service`，`jobs.api` 只剩 Lambda 直接呼叫的入口。
- 原則、不變條件與移除條件一起寫進 `apps/backend/CLAUDE.md` 的「模組依賴方向」。

**替代方案**：保留信封，只拿掉入口的內部請求分支。不採用：信封的錯誤代號與訊息表只剩一個同行程的使用者，多一層轉換就多一份要和 HTTP 回應對齊的表。

### 回應模組併回路由模組，未知路由改用 router 的同一個函式

- `routes.job_responses` 併入 `routes.jobs`，`routes.package_responses` 併入 `routes.packages`。兩個入口的匯入邊界測試改成只允許 `routes` 與各自的路由模組。
- `router` 新增 `answer_by_route_key(event, context, route_table)`：
  - 依 `routeKey` 查表，找到就交給處理函式。
  - 找不到就印 `http_route_unknown`，回 404「未知的路徑: <path>」。
  - 兩個路由模組的 `handle_http_event` 都改成呼叫它。
- 路由表仍各自定義在 `routes.jobs`、`routes.packages`（名稱 `_ROUTES` 不變），路由表與模板的對照測試（`tests/test_route_table_template.py`、`infra/contract/platform/route_tables_test.go`）不用改。
- **`routes/jobs.py` 匯入 `jobs.service` 的邊界**（apply 1.4 時補上的決策）：
  - 衝突：`job_status_response` 併入之後，`routes/jobs.py` 自己就匯入 `jobs.service`，可是現有的邊界測試 `test_job_routes_submit_regular_jobs_only_through_the_submission_flow` 規定這個檔案不能匯入 `jobs.service`，用意是讓 `POST /api/photos` 不能繞過 `jobs/api.py` 的欄位檢查。
  - 改法：
    - 從禁止清單拿掉 `jobs.service`，改成新的規則：`routes/jobs.py` 從 `jobs.service` 只能用 `get`。
    - 狀態查詢用到的例外改從 `jobs.errors` 匯入。
    - `jobs.api`、`jobs.repository`、`workers`、`storage` 仍禁止。
    - 新規則同樣以 `ast` 看守，並以合成的原始碼確認它擋得下 `create_submission` 這類寫入函式。
  - 理由：狀態查詢的規則只在 `jobs.service.get`（內部 API 的 `get` 沒有呼叫者，見「記錄 get 操作的呼叫者」），直接呼叫符合「路由模組一律直接呼叫規則」；提交的欄位檢查只在 `jobs/api.py`，寫入函式仍不能從路由直接呼叫，「每個操作的欄位檢查只有一份」的不變條件不變。
  - 替代方案：
    - 不合併 `routes.job_responses`。不採用：違反 spec「The job service loads only job code」的路由模組允許清單（只有 `routes` 與 `routes.jobs`）。
    - 整個放行 `jobs.service`。不採用：路由檔就能直接呼叫 `create_submission`，繞過欄位檢查而沒有測試擋下。

### 模板收回照片函式的權限、S3 設定與匯出

`infra/photo-resources.yaml`：

- `PythonPolicy` 刪除 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`，只留 03 加的 `LambdaJobServiceInvoke`。
- 邏輯 ID 與政策名稱都不變，CloudFormation 只更新政策內容（新增一個政策版本，與目前的做法相同）。
- 參數 `PythonPolicyName` 的 `Description` 改成「呼叫任務服務的受管政策名稱」。
- `PythonFunction` 的環境變數刪除 `S3_BUCKET_NAME`（`PACKAGER_FUNCTION_NAME` 若還在也刪除），只留 `DEBUG_MODE` 與 `JOB_SERVICE_FUNCTION_NAME`。測試環境的 `FunctionDescription` 改成 `Dedicated test Python extraction worker.`。
- 刪除輸出 `PythonFunctionArn`。
- `PackagerFunctionArn` 的 `Description` 改成「給同一環境的 API Gateway stack 匯入」；`JobServiceFunctionArn` 改成「給同一環境的 API Gateway stack 與 AI 解析器 stack 匯入」（`infra/ai-parser.yaml` 也匯入它，apply 1.6 時照實寫）。

**順序與安全性**：

- 3.0.0 起的照片函式程式已經不讀寫 S3、不呼叫自己、不呼叫打包服務。所以同一次 stack 更新裡，程式與權限不同時生效也沒關係：部署當下還在跑的 3.0.1 worker 不需要被收回的權限。
- 演練用照片函式日誌群組的 `AccessDenied` 確認。
- `storage.s3` 的預設儲存桶名稱不會被照片函式用到：新的邊界測試要求照片函式的匯入鏈不含 `storage`、`jobs.service`、`jobs.repository`。就算有人日後加回匯入，照片函式也沒有任何 S3 權限，只會得到 `AccessDenied`，不會寫到別的儲存桶。
- **匯出移除的前提**：CloudFormation 不允許移除仍有 stack 匯入的 export，若 05 沒有在某個環境部署，那個環境的 photo-resources 更新會失敗並回滾，不會留下一半的狀態。05 已在兩個環境部署（見 Context），演練前與合併前仍確認測試與正式環境都沒有匯入方，不靠失敗來發現：測試環境以 `naver-test-deployer` 執行 `list-imports`；正式環境因 `naver-readonly` 沒有 `cloudformation:ListImports` 權限（apply 時實測），改以它讀每個 stack 已部署的模板，確認沒有 `Fn::ImportValue` 匯入 `PythonFunctionArn`。

**合約測試**（`infra/contract/shared/photo_resources_test.go`）：

- `TestPhotoResourcesExports` 改成兩個輸出。
- 照片函式的受管政策只允許呼叫任務服務（不帶版本與 `:*` 兩個 ARN），沒有任何 S3 動作。
- 照片函式沒有 `S3_BUCKET_NAME`、`PACKAGER_FUNCTION_NAME`。
- `TestPhotoResourcesSelfInvokeCoversQualifiedArns` 只檢查打包服務。

### 版號、回復與文件

- **版號**：`apps/backend/pyproject.toml` 3.0.1 → 3.0.2（patch：沒有對外行為改變；3.0.1 已由 `fix-regular-dispatch-and-debug-logs` 使用並有 tag），在 `apps/backend` 執行 `uv version --bump patch`，`uv.lock` 一起更新。
- **回復**：
  - 只 revert 這一步的 PR，就回到 3.0.1 的程式與模板，權限與匯出都回來，可以安全回復。
  - 要回到 3.0.0 以前（04 之前的 Python），必須依序先 revert 這一步，再回復平台到 1.3.0（05 之前），最後才回復 Python。
  - 這一步之後，平台不能低於 `platform-v1.3.1`：1.3.0 的模板匯入 `PythonFunctionArn`，而這個匯出已不存在，部署會失敗。
  - `infra/README.md` 的「回復的下限」寫清楚這個順序。
  - **Python 映像的回復下限**：這一步之後，`prod-photo-resources` 的映像不能回到 `backend-v2.5.0` 之前。照片函式已沒有任何 `jobs/*` 權限，2.5.0 之前的擷取 worker 直接讀寫 `jobs/`，會被 S3 以 `AccessDenied` 擋下。這個下限和 05 寫下的（平台 1.3.1 之後不能低於 2.5.0）相同，`infra/README.md` 的那一列補上這個理由。
- **文件**：
  - `apps/backend/CLAUDE.md`：照片函式只跑擷取 worker；`event_ignored`；已刪除的模組；打包路由直接呼叫打包規則；`router.answer_by_route_key`。
  - `apps/backend/README.md` 與 `apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`：環境變數表（照片函式不再有 `S3_BUCKET_NAME`、`PACKAGER_FUNCTION_NAME`）、入口說明，三份內容一致。
  - `infra/README.md`：照片函式的權限、匯出表刪除 `PythonFunctionArn` 那一列、回復下限。
  - **#81 留給 06 的說明修正**：
    - **寫死的正式版本**（第 3 條）：寫著「目前正式是 `backend-v3.0.1`」或「目前是 `backend-v3.0.1`」的地方（`apps/backend/CLAUDE.md`、`infra/README.md` 兩處、`apps/backend/README.md` 與兩份 docs README），改成只寫前提「後端 3.0.0 以後」，或寫「合併當時正式是 `backend-v3.0.1`」。正式版本會繼續前進，寫死現況很快就過時。
    - **節流 503 的說明只留一份**（第 9 條）：完整說明只留在 `infra/README.md` 的「API Gateway 改接任務服務的部署」。`infra/README.md` 的路由說明，以及 `apps/backend/CLAUDE.md` 開頭與 API Routes 表下方的說明，改成一句摘要加章節名稱。同一段寫好幾次，改一處就會漏另外幾處。
    - **Python 原始碼註解**（第 6 條）：`job_service_app.py`、`routes/jobs.py`、`jobs/__init__.py`、`app.py`、`workers.py` 的 `_serialize_sync_payload` 不再寫照片函式轉送，隨改到這些檔案的任務一起改。

### 記錄 get 操作的呼叫者

#69 的交接要求完成時記錄任務服務 `get` 操作的呼叫者，#69 與 #70 都完成後仍沒有呼叫者就開 issue 移除。

做法：在 `apps/backend/src`、`apps/backend-go`、`apps/web/src` 搜尋送出 `"op": "get"`（Python 的 `JobServiceOperation.GET`、Go 的 `JobServiceOperationGet`）的程式。結果寫在 #69 的留言；沒有呼叫者時開新 issue，標題寫「移除任務服務沒有呼叫者的 get 操作」，本文引用 #69 的交接與搜尋結果。

### 開 issue 移除過渡用的舊任務分支

任務服務與照片函式裡還有兩段只為 03、04 之前建立的任務保留的分支：

- 沒有 `parser` 的任務當成一般任務（`claim` 與 `create` 的比對，共用範例 `claim_legacy_without_parser`）。
- 一般任務沒有 `expires_at` 時以 `created_at` 加 300 秒推算期限（`regular_job_deadline` 與 `REGULAR_JOB_LIFETIME_SECONDS`）。

04 上線後，所有新任務都由 `create` 建立、帶 `parser` 與 `expires_at`；`jobs/` 的生命週期是 1 天（`infra/platform/photo-storage.yaml` 的 `ExpirationInDays: 1`），所以 04 之前建立的舊任務會被 S3 刪除，刪完之後這兩段分支就沒有用途。S3 以物件最後一次寫入的時間加 1 天、再往後取到下一個 UTC 午夜算出到期時間，到期之後才非同步刪除，可能再晚幾天；舊任務被擷取 worker 寫回結果或被狀態查詢收斂時，最後寫入時間也會更新。所以「04 上線超過 1 天」只是大約的時間點，刪除前要直接確認 `jobs/` 底下已經沒有缺少 `parser` 欄位的任務文件（06 封存前的 `/spectra-review`（審查 PR #184 的程式與文件）指出後更正：原本寫 04 上線超過 1 天之後舊任務就都已刪除，沒有算進取到午夜與非同步刪除）。

- 這一步不刪：分支橫跨任務服務的規則與共用範例，刪除要另外改 Go 的範例預期，不和收權限放在同一個 PR。
- 任務 3.1 開 issue「移除 03、04 之前任務的過渡分支」，本文列出兩段分支、刪除條件（`jobs/` 底下已經沒有缺少 `parser` 欄位的任務文件，也就是 04 之前建立的舊任務都已被 S3 生命週期刪除；最早在 04 上線 1 天多之後）與要一起改的共用範例。
- 同一個 issue 也記錄 Web 的過時註解：`apps/web/src/lib/api/photos.ts` 與 `apps/web/src/lib/api/client.ts` 仍寫「`POST /api/photos` 由照片函式處理」「到 #69 之前不看 `Idempotency-Key`」，留到下一次 Web 發版時一起改（只改註解不值得單獨 bump Web）。

### 演練與上線

**演練**（測試環境）：

- **前提**：`test-api-gateway` 已是 05 的版本，以 `aws cloudformation list-imports --export-name test-PythonFunctionArn` 確認沒有匯入方。
- **部署**：以 Deploy Test 部署分支（建置並推送映像；模板仍取自 `main`），結束後執行 `gh workflow disable deploy-test.yml`。再以 `naver-test-deployer` 用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單、說明後執行，`PythonImageUri` 沿用剛部署的值。不做這一步，測試環境的照片函式仍保有舊的權限與匯出，演練看不到收回權限的效果。預期變更清單：`PythonPolicy`（Modify）與 `PythonFunction`（Modify，環境變數）兩項；映像已由 Deploy Test 換好，所以沒有映像的變更（正式的預覽換成新映像，另外有三支函式的映像）。CloudFormation 的變更集只列資源，不列輸出，輸出的移除在執行後以 `describe-stacks` 的 Outputs 與 `list-exports` 確認 `test-PythonFunctionArn` 已消失。
- **操作**：用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成：
  - 一般任務與 AI 任務各一次，看相簿、全部下載（ZIP 只存到 scratchpad）。
  - 一篇不存在的文章。
- **直接呼叫**：以測試部署者 profile 直接呼叫兩支函式：
  - 照片函式：API Gateway 形狀的事件、字串 `"requestContext http"`、`{"requestContext": "http"}`。
  - 打包服務：`{"op": "get_package", "package_id": "p1"}`。
- **紀錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在演練任務下方。照片函式另記 Init Duration 與 Max Memory Used，和 05 演練的數字並列（匯入的模組變少，預期 Init Duration 下降；這是推論，以演練的數字為準）。
- **遮蔽**：紀錄中的帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。

**合併前**：

- 以 `naver-readonly` 確認 `prod-PythonFunctionArn` 沒有匯入方，以及 `platform-v1.3.1` 的 Platform CD run 成功。
- 比照 `infra/README.md` 的發版檢查清單預覽 `prod-photo-resources` 的變更清單（`PythonImageUri` 換成演練時建置的映像），預期只有 `PythonPolicy`（Modify）、`PythonFunction`（Modify，映像與環境變數）、`PackagerFunction` 與 `JobServiceFunction`（Modify，映像），沒有 `Replacement: True`。變更集不列輸出，`PythonFunctionArn` 的移除在合併、Backend CD 部署之後，以 `naver-readonly` 的 `describe-stacks` 與 `list-exports` 確認。

**上線後**（正式確認）：

- 正式送一篇一般任務與一篇 AI 任務，並各打包一次。
- 照片函式的日誌群組沒有 `AccessDenied`、`event_ignored` 與錯誤。
- 任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`，排除 `status = "completed"` 的重複送達）與 `job_result_failed` 都是 0 筆。
- 照片函式、任務服務、打包服務的 `Errors`、`Throttles`，以及任務服務的 `AsyncEventsDropped` 沒有異常。

## Implementation Contract

- **照片函式入口**（`apps/backend/src/app.py`）：
  - `lambda_handler(event, context)` 先 `helper.clear_logs()`，再 `helper.debug_print(_describe_event(event))` 記一行摘要。摘要的文字與 3.0.1 相同；判斷 HTTP 事件改用 `app.py` 自己的檢查（事件、`requestContext`、`http` 三層都是 dict）。
  - `event` 是 dict 且含 `_async_worker` 時，呼叫 `workers.dispatch(event, WORKER_TYPES, context)`（`WORKER_TYPES` 只有 `photos`），回傳 `None`。
  - 其他情況以 `helper.log_event({"event": "event_ignored", "reason": "not_a_worker_event"})` 印一行，回傳 `None`。
  - 不匯入 `router`、`routes`、`request_body`、`response_builder`、`storage`、`jobs.service`、`jobs.repository`、`packager`。
- **打包服務入口**（`apps/backend/src/packager_app.py`）：
  - 順序是 `helper.clear_logs()` → `_async_worker` 事件交給 `workers.dispatch` → `router.is_http_api_event` 為真交給 `routes.packages.handle_http_event`。
  - 其他事件印 `{"event": "event_ignored", "reason": "unsupported_event"}`，回傳 `None`。
- **`router`**：
  - `extract_route_info(event)`：`event`、`requestContext`、`http` 任何一層不是 dict 時回 `("", "")`；`rawPath` 不是字串時路徑是 `""`；`method` 不是字串時方法是 `""`。
  - 新增 `answer_by_route_key(event, context, route_table)`：
    - `routeKey` 是字串且在表中，就呼叫處理函式。
    - 否則印 `{"event": "http_route_unknown", "route_key": <routeKey>}`，回 `build_response(404, {"error": f"未知的路徑: {path}"})`。
  - 刪除 `route`、`find_handler` 與登記表。
- **`routes.jobs`**：併入 `job_status_response`；`handle_http_event` 呼叫 `router.answer_by_route_key(event, context, _ROUTES)`。
- **`routes.packages`**：
  - 直接呼叫 `packager.service.request_package(job_id, indices, context)` 與 `packager.service.get_status(package_id)`，依上面的表轉成回應。
  - 併入原 `routes.package_responses` 的回應組裝。
  - `handle_http_event` 呼叫 `router.answer_by_route_key`。
- **刪除的檔案**：
  - `apps/backend/src/routes/photos.py`
  - `apps/backend/src/routes/job_responses.py`
  - `apps/backend/src/routes/package_responses.py`
  - `apps/backend/src/packager/api.py`
  - `apps/backend/tests/test_photo_submission_forward.py`
- **刪除的型別**：`data_models.PackagerOperation`、`data_models.PackagerErrorCode`（刪除前確認 `src` 與 `tests` 沒有其他使用者）。
- **新紀錄事件**：`event_ignored`，欄位 `event`、`reason`（`not_a_worker_event` 或 `unsupported_event`），不含事件內容。
- **新測試**：`apps/backend/tests/test_photo_function_entry.py`，涵蓋 spec「The photo function runs only the extraction worker」的三個情境。
- **改寫的測試**：`apps/backend/tests/test_debug_output_scope.py` 的 `POST /api/photos` 情境改成直接送給任務服務入口，另加照片函式收到同一事件只記摘要與 `event_ignored`、不含標記的情境。
- **模板**：見決策「模板收回照片函式的權限、S3 設定與匯出」。
- **版號**：`apps/backend/pyproject.toml` 與 `apps/backend/uv.lock` 為 3.0.2。

## Risks / Trade-offs

- [收回權限的同一次更新裡，舊 worker 仍在執行] → 3.0.1 的 worker 已不需要被收回的權限（03 起經任務服務讀寫）；演練與正式確認都看照片函式日誌群組的 `AccessDenied`。
- [05 沒有在某個環境部署就合併] → CloudFormation 拒絕移除仍被匯入的 export，那次更新失敗並回滾；合併前以 `list-imports` 確認，不靠失敗來發現。
- [打包回應在改寫中走樣] → 回應表在 04 已改成直接打路由的測試，這一步先讓那些測試在改寫前後都通過，再刪除信封。
- [日後有人把 API Gateway 路由接回照片函式] → 照片函式不再匯出 ARN，平台模板無法匯入；就算直接呼叫，也只會被忽略並留下 `event_ignored`。
- [Python 回復到 04 之前要三步] → 回復順序寫進 `infra/README.md` 的「回復的下限」，這是拆 change 換來的代價，每一步都能單獨回復。

## Migration Plan

1. 1.x 任務在一個分支完成：先改程式與測試，再改模板與合約測試，最後是版號與文件。
2. 在測試環境演練（2.1）。
3. 合併前確認正式環境沒有 `prod-PythonFunctionArn` 的匯入方，並預覽變更清單（2.2）。
4. 開 PR、審查、合併，Backend CD 部署 `backend-v3.0.2`，正式確認（2.3）。
5. 在 #69 留言並記錄 `get` 的呼叫者（3.1）。

**回復**：revert 這一步的 PR，並把版號改成比 3.0.2 新的 patch（例如 3.0.3；revert 之後版號回到 3.0.1，它已有 tag，沿用會被 Backend CD 略過），Backend CD 就會以 3.0.1 的程式與模板部署，權限與匯出都會回來。
