## Context

GitHub issue #61（「Python 第一層重構，依職責拆分 photos.py 與儲存層」）依「後端與 CI/CD 對齊計畫」（2026-12-04 定案）的「Python 依『為什麼會改』拆分」，要把 `apps/backend/src/routes/photos.py` 與 `src/job_store/` 拆成 `routes`、`workers`、`jobs`、`extraction`、打包、`storage`，並要求「先補一般任務流程的測試（提交、worker、`package_status`）」。這個 change 只做補測試的部分；搬移由 `02-split-python-backend-by-responsibility` 負責。兩個 change 的規劃在 2026-12-09 經過一次架構審查，這份 design 已納入審查結果。

目前的測試與它們的接線：

- `test_ai_job_state.py`：以記憶體 S3（`FakeS3`，含 ETag 與條件寫入前的搶先回呼；`get_object` 忽略 `Bucket`）換掉 `JobStore` 的 `_s3`，再以 `mock.patch.object(photos, "job_store", ...)` 接上，直接呼叫 `photos._handle_status(body, now=...)`。讀取 `apps/backend/tests/fixtures/ai-photo-jobs.json`，並以 `from job_store.job import JobStore` 建立 store。
- `test_ai_packaging.py`：以 `FakeJobStore`（自己實作一份 `expire_ai_job_if_needed`）、`FakePackageStore`、`FakeLogStore` 取代 `photos` 的三個模組變數，直接呼叫 `photos._handle_package`、`photos._handle_submit`、`photos.handle_package_worker`，並斷言 `cache_lookups`、`expiry_checks`、`etag_reads`、`created_packages` 這類內部呼叫紀錄；以 `from job_store.job import is_ai_job_expired` 模擬格式錯誤。`FakePackageStore.update_package` 找不到文件時會自動建立，真實 store 則什麼都不寫。「持續競爭後重讀」的案例（`reread_processing`、`reread_failed`、`reread_missing`）以直接拋出 `RuntimeError` 的假 store 做出來。
- `test_ai_image_download.py`：純函式（`_unique_ai_zip_filenames`、`_validate_ai_image_url`、`_download_images_async` 以 `client_factory` 注入）直接呼叫；另有 `package_single_ai_photo`、`package_ai_photos` 兩個輔助函式經過 `photos.handle_package_worker` 並使用假 store。
- `test_routes.py`：以 `from job_store.base import BaseStore` 掃描 `routes.*` 模組變數裡的 store 實例，把它們的 `_s3` 換成替身，至少要找到 3 個。
- 一般任務的提交、擷取 worker（`handle_async_worker`）、狀態查詢與 `package_status` 沒有測試。

後端行為的事實（測試的預期值，皆已對照程式）：

- `lambda_handler` 只要事件含 `_async_worker` 這個 key 就當成背景事件，依 `_worker_type` 分派，沒帶時當成 `photos`，不認得的類型直接回傳 `None`。
- 提交與打包都以 `boto3.client("lambda").invoke(FunctionName=context.invoked_function_arn, InvocationType="Event", ...)` 派送，Lambda client 在每次派送時才建立；三個 store 在 `routes/photos.py` 載入時各自以 `boto3.client("s3")` 建立 client，bucket 名稱在 `job_store/base.py` 載入時讀 `S3_BUCKET_NAME`、沒設定時用 `naver-blog-download-jobs`。
- 讀 JSON 只把 `NoSuchKey` 當成不存在，其他 S3 錯誤往外拋；但讀快取索引（`find_by_cache_key`）與檢查 ZIP（`zip_exists`）時，任何 `ClientError` 都當成沒有快取；快取索引指向的打包文件則照一般規則讀取，只有 `NoSuchKey` 算沒有快取。正式環境的 Python 角色沒有 `s3:ListBucket`（`infra/photo-resources.yaml` 的 `AllowBucketObjectCheck` 只在測試環境成立），S3 對不存在的物件回 `AccessDenied`：狀態查詢因此回 500（#44），打包則因為上述寬鬆處理而正常。
- 任務與打包狀態的更新是先讀再整份寫回，文件不存在時什麼都不寫。
- 擷取與打包 worker 都在 `finally` 以 `LogStore` 寫入 `jobs/{id}/{id}_logs.json`（內容 `{"job_id": id, "logs": [...]}`），打包 worker 的 id 是 `package_id`。
- 一般任務（沒有 `parser: "ai"`）送打包時不檢查狀態；打包 worker 以「有沒有 result」判斷。一般任務的 ZIP 內檔名由 `_download_images_async` 依網址決定，沒有副檔名時用「這次選取範圍內的位置」命名。

## Goals / Non-Goals

**Goals:**

- 一般任務的提交、擷取 worker、狀態查詢、打包、快取、打包 worker 與 `package_status` 都有經由 `app.lambda_handler` 的測試，並在目前的程式上通過。
- 測試斷言對外看得到的結果：HTTP 狀態碼與 body、每個 S3 位置寫入的 JSON 與請求參數、Lambda 收到的事件、寫入與派送的先後順序，以及 S3 回錯誤時的現況。
- 替身與接線分成兩個檔，`02-split-python-backend-by-responsibility` 搬移程式時只改接線檔，替身與測試案例一字不改。
- 以實際改壞正式程式的抽查證明安全網會擋下退化。
- spec 描述的是行為，不寫死程式結構，搬移前後都成立。

**Non-Goals:**

- 不改 `apps/backend/src/` 的任何檔案；測試發現的既有問題（#44 的 500、#64 的檔名與未檢查狀態、#72 的 log 位置）照現況斷言，不在這裡修正。spec 寫的「不存在回 404」是程式在 S3 回 `NoSuchKey` 時的行為；正式環境因為沒有 `s3:ListBucket` 實際收到 `AccessDenied` 而回 500，由 #44 處理。
- 不搬移共用任務案例（`apps/backend/tests/fixtures/ai-photo-jobs.json`），由 `02-split-python-backend-by-responsibility` 搬到 `contracts/job/`；這裡只把讀取路徑集中到接線檔的常數。
- 不刪除或弱化既有測試的任何情境或 subTest 案例：改寫時每個 `# spectra-scenario:` 標記、每個 subTest 案例名稱與它驗證的行為都保留。
- 不測 Playwright 擷取本身（真的瀏覽器與 Naver 頁面）；流程測試以替身取代擷取函式。

## Decisions

### 先補測試，經由 Lambda 入口，替身與接線分成兩個檔

流程測試只呼叫 `app.lambda_handler`：HTTP 請求以 API Gateway v2 事件送入，背景 worker 以 Lambda 替身記錄到的 payload 再交給 `app.lambda_handler` 執行。測試輔助分成兩個檔：

- `apps/backend/tests/flow_fakes.py`：所有替身與共用的斷言輔助，**不匯入**任何 `src/` 底下的模組，也不知道替身要接到哪裡。
- `apps/backend/tests/flow_wiring.py`：唯一知道後端結構的地方——匯入 `app`、把 S3 替身接到目前的三個 store（`routes.photos` 的 `job_store`、`log_store`、`package_store` 的 `_s3`）、以替換 `boto3.client` 接上 Lambda 替身、以替換 `routes.photos.download_images_from_naver_blog` 接上擷取替身、以替換 `httpx.AsyncClient` 接上圖片下載替身，並以 `addCleanup` 還原；共用任務案例的路徑也是這裡的一個常數。測試模組只透過它取得 `app` 與替身。

既有測試改用這組替身：`test_ai_job_state.py`、`test_routes.py`、`test_ai_packaging.py`，以及 `test_ai_image_download.py` 的 `package_single_ai_photo`、`package_ai_photos`，都改成經由 `app.lambda_handler`；原本對內部呼叫紀錄的斷言，改成對 S3 與 Lambda 呼叫紀錄的等價斷言（例如「拒絕打包時沒有讀取 `packages/cache/` 底下的 key、沒有寫入 `packages/` 底下的任何 key、沒有呼叫 Lambda」）。原本直接送 worker 事件、依賴 `FakePackageStore` 自動建立文件的測試，要先在 `packages/{package_id}/{package_id}_results.json` 放一份 `processing` 的打包文件，不得以放寬斷言的方式讓它通過。`test_ai_image_download.py` 只測純函式的測試照舊直接呼叫函式（下一步只改匯入位置與隨之改變的模組、函式名稱）。

- 理由：`02-split-python-backend-by-responsibility` 會把逾時收斂從 store 搬到任務服務，假 store 的介面一定會失效；改在 S3 與 Lambda 的邊界替換，測試案例搬移前後都成立。替身與接線分檔後，`git diff` 就能機械地證明下一步只改了接線，替身沒有被放寬。
- 替代方案：替身與接線放同一個檔（原規劃的 `flow_support.py`）。不採用：審查指出這樣無法區分「改接線」與「放寬替身」。
- 替代方案：保留既有的假 store，搬移時改指向新模組。不採用：搬移的同時要重寫假 store 的介面，證明不了行為不變。

### 記憶體 S3 要能重現正式環境的錯誤與重讀競爭

`flow_fakes.py` 的記憶體 S3 提供：

- `get_object`（回傳 body 與 ETag；不存在時拋 `NoSuchKey`）、`put_object`（支援 `IfMatch`，ETag 不符拋 `PreconditionFailed` 412）、`upload_file`、`head_object`（不存在時拋 404 的 `ClientError`）、`generate_presigned_url`（回傳含 key、有效秒數與呼叫序號的網址，同一個 key 每次產生的網址都不同）。
- **錯誤注入**：對指定的操作與 key 拋出任意 `ClientError`（例如讀快取索引得 `AccessDenied` 403、`head_object` 得 403、讀任務得 `AccessDenied`），可設定只生效一次或每次。
- **任一操作之前的回呼**：在每次 `get_object`、`put_object`、`head_object`、`upload_file` 執行前呼叫，帶操作名稱、key 與這個操作的第幾次呼叫；測試可在回呼裡改寫或刪除物件、或拋出錯誤。「持續競爭後重讀」的案例（三次條件寫入衝突、最後一次重讀仍逾期，接著入口或 worker 再讀一次時任務已改為 `failed` 或已被刪除）以它重現。
- **完整的請求紀錄**：每次呼叫記錄 `Bucket`、`Key`、`IfMatch`、`ContentType`、`ExpiresIn` 等參數；測試斷言所有呼叫使用同一個 bucket，且等於 `S3_BUCKET_NAME` 環境變數、沒設定時為 `naver-blog-download-jobs`。
- **依序事件紀錄**：S3 替身與 Lambda 替身寫入同一份有序紀錄，測試據此斷言「任務文件寫入先於派送」「打包文件與快取索引寫入先於派送」「上傳 ZIP 先於把打包標為 `completed`」。

其他替身：Lambda 替身記錄 `FunctionName`、`InvocationType` 與解析後的 `Payload`；擷取替身依測試設定回傳 `DownloadResult` 或拋出例外；圖片下載替身以 `httpx.MockTransport` 包裝真的 `httpx.AsyncClient`，依網址回傳內容或錯誤狀態碼，並記錄請求的網址；時間以在單一測試內替換 `time.time` 控制。

- 理由：審查指出三個安全網的洞——只回 `NoSuchKey` 的替身抓不到「快取遇到 `AccessDenied` 改回 500」這個只在正式環境出現的退化；只能在條件寫入前動手的回呼做不出 `reread_missing`、`reread_failed`；忽略 `Bucket` 的替身抓不到搬動 `S3_BUCKET_NAME` 讀取時的錯誤。
- 替代方案：沿用 `test_ai_job_state.py` 現有的 `FakeS3`。不採用：它沒有錯誤注入、讀取前回呼、`head_object`、`upload_file` 與參數紀錄。

### 安全網要證明會擋下退化

除了在舊程式上通過，還要：

- **破壞性抽查**：在不提交的工作區，對正式程式逐一做以下改動，確認至少一個測試失敗後還原：打包 log 的前綴改成 `packages/`、擷取 worker 不寫 `updated_at`、AI 打包被拒絕時 409 改成 404、提交的派送 payload 少 `blog_url`、快取查詢不檢查 ZIP 是否存在、讀快取索引只接住 `NoSuchKey`、先派送再寫任務文件、一般任務的打包在入口加上「必須已完成」的檢查、不認得的 `_worker_type` 改成拋出錯誤。結果（改動與失敗的測試名稱）列在 PR 說明。
- **對照表**：PR 說明附「spec 情境 → 測試方法」對照，涵蓋這個 change 的 delta spec，以及沒有修改但這次補了測試的 requirement（「Package status query returns current state」、「Package worker downloads images and creates ZIP」）。`spectra coverage` 只列 delta spec 的情境，不足以涵蓋後者。
- **subTest 案例對照**：改寫既有測試時，逐一列出改寫前後每個測試方法的 subTest 案例名稱（例如 `reread_processing`、`reread_failed`、`reread_missing`、`missing`、`text`、`boolean`、各種 `INVALID_INDICES_CASES`），兩邊必須相同。

- 理由：測試在舊程式上通過，只證明它們沒有寫錯預期值，不證明它們擋得住退化；抽查清單就是下一步搬移最容易改壞的地方。

### 分成兩個 change：先合併測試安全網

使用者 2026-12-09 選擇以兩個 PR 完成 #61。整體任務超過 15 個，依 Spectra 的拆分規則拆成兩個有先後順序的 change，一個 change 對應一個 PR：這個 change（PR 1）只改測試與 spec，`02-split-python-backend-by-responsibility`（PR 2）搬移程式。

- 理由：安全網先在舊程式上通過並合併，才確定它描述的是目前的行為；PR 2 的審查只要確認替身與測試案例沒有被改動。
- 替代方案：一個 change、兩個 PR。不採用：任務數超過一個 change 的上限，而且兩個 PR 的 spec 影響不同（這個 change 寫下現有行為，PR 2 不改任何行為）。

### Spec 補上一般擷取並改寫打包的 requirement

新增 capability `backend-photo-extraction`，寫下一般擷取的提交、擷取 worker 與狀態查詢，包括「任務文件不存在時 worker 不建立它」與「讀任務遇到 `NoSuchKey` 以外的 S3 錯誤時往外拋」。`backend-image-packaging`：

- 「PackageStore manages S3 state」改名為「Package state is stored in S3」，改以存放位置、寫入順序與快取規則描述，並寫明讀快取索引與檢查 ZIP 遇到任何 S3 錯誤都算未命中。
- 「Async worker dispatch supports package type」改成描述派送的 payload、「含 `_async_worker` 這個 key 就是背景事件」與「不認得的 worker 類型直接忽略」。
- 「Package status query returns current state」補上缺少 `package_id` 的 400。
- 新增「Package worker logs keep their current location」（打包 log 目前存在 `jobs/{package_id}/`，#72 修正時改這個 requirement）與「Regular jobs are packaged without a status check」（一般任務打包不檢查狀態、worker 的兩種失敗訊息、一般任務的 ZIP 內檔名規則、打包文件不存在時不建立；#64 改成要求已完成時改這個 requirement）。

- 理由：requirement 不寫死類別與檔名，搬移前後都成立；把「目前就是這樣、之後才改」的行為寫成 requirement，下一步搬移時有對照，#44、#64、#72 修改時也有明確的 delta。流程測試以 `# spectra-scenario:` 對應這些情境。
- 替代方案：把一般擷取寫進 `backend-api-routes`。不採用：該 spec 的 Purpose 是「後端開放哪些路由」，一般擷取的任務規則與存放位置不屬於它；而 #69 會把一般擷取改成擷取 worker，獨立的 capability 比較好修改。

### 只改測試，不升版

這個 change 只改 `apps/backend/tests/` 與 spec，不 bump `apps/backend/pyproject.toml`。合併後 Backend CI 執行，Backend CD 依既有規則略過，以 notice 列出 `apps/backend` 底下未部署的變更。

- 理由：部署的映像不包含測試；依根目錄 CLAUDE.md，只影響開發的改動不需要部署。

## Implementation Contract

**測試輔助：**

- `flow_fakes.py`：決策「記憶體 S3 要能重現正式環境的錯誤與重讀競爭」列出的替身、依序事件紀錄，以及 API Gateway v2 的 `POST /api/photos` 事件建構函式（含 `rawPath`、`requestContext.http.method`、`requestContext.stage`、JSON body）與帶 `invoked_function_arn`（帶 alias 的 ARN）的 `context`。不匯入 `src/` 的任何模組。
- `flow_wiring.py`：一個接線函式（例如 `install_backend_fakes(test_case)`）一次換上全部替身並以 `addCleanup` 還原，回傳讓測試取用 `app`、替身與「執行記錄到的 worker payload」的物件；共用任務案例的路徑常數與讀取函式。

**流程測試涵蓋的行為：**

- `test_extraction_flow.py`：spec `backend-photo-extraction` 的三個 requirement 的每個情境與範例表——提交（含寫入先於派送）、缺少 `blog_url`、不認得的 action、四種擷取結果、沒帶 `_worker_type` 的事件、每種結果都寫 log、任務文件不存在時不建立、三種狀態查詢、缺少 `job_id`、`NoSuchKey` 回 404、`AccessDenied` 往外拋、查詢一般任務不寫入 S3。
- `test_packaging_flow.py`：一般任務的打包——新打包回 202 與派送 payload、打包文件與快取索引的內容與寫入順序、快取命中回 200 且帶新的預先簽名網址、快取未命中範例表的七種情況（含讀快取索引得 `AccessDenied`、檢查 ZIP 得 403）、讀打包文件得 `AccessDenied` 時錯誤往外拋、`indices` 格式錯誤時 S3 完全沒有被讀取、缺少 `job_id` 的 400、不存在的任務回 404；打包 worker 的成功（ZIP 內容、`file_count`、`file_size`、上傳先於標為完成）、部分下載失敗、全部失敗（`所有圖片下載失敗`）、處理中的一般任務被受理後失敗、兩種失敗訊息範例表、一般任務的 ZIP 內檔名範例表、打包文件不存在時不建立；`package_status` 的五種回應；打包 log 的位置與 `jobs/{package_id}/` 底下沒有其他物件；不認得的 worker 類型被忽略。
- 每個測試方法以 `# spectra-scenario: <capability> / <scenario>` 標記它驗證的情境。

**失敗模式：** 測試發現與預期不同的既有行為時，以目前的行為為準更新預期值並在 PR 說明列出，不修改 `src/`；若目前的行為與 spec 寫的不同，修改這個 change 的 spec 使其描述目前的行為。

**驗收：**

- 在 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests -v`，全部通過；PR 說明附上測試名稱清單，供 `02-split-python-backend-by-responsibility` 比對。
- `git diff --stat main -- apps/backend/src` 沒有輸出。
- `uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 通過。
- 既有測試改寫前後的 `# spectra-scenario:` 標記集合與 subTest 案例名稱都相同。
- `git grep -n "job_store\|JobStore\|PackageStore\|LogStore\|BaseStore\|_handle_\|handle_package_worker\|handle_async_worker\|download_images_from_naver_blog" -- apps/backend/tests` 只命中 `flow_wiring.py`；`flow_fakes.py` 沒有匯入 `src/` 的模組。
- 破壞性抽查的每一項都至少讓一個測試失敗，且抽查後 `git status` 顯示 `src/` 沒有改動。

**範圍邊界：** 只改 `apps/backend/tests/` 與這個 change 的 spec。不改正式程式、CI workflow、Go 與共用任務案例的位置。

## Risks / Trade-offs

- [改寫既有測試時遺漏某個斷言，安全網變弱] → 改寫前後比對 `# spectra-scenario:` 標記集合與 subTest 案例名稱，並逐一對照原本斷言的結果（回應碼、錯誤訊息、是否寫入、是否派送、條件寫入帶的 `IfMatch`）。
- [以 S3 呼叫紀錄取代內部呼叫紀錄，斷言意義改變] → 只替換成對外等價的事實：沒查快取等於沒有讀快取索引，沒建立打包等於沒有寫入 `packages/`，`expiry_checks` 的次數等於條件寫入的次數。
- [替換 `time.time` 也影響 log 的時間戳記] → 只在單一測試內替換，且不斷言 log 的時間戳記。
- [接線依賴目前結構的內部細節] → 刻意集中在 `flow_wiring.py`，由 `02-split-python-backend-by-responsibility` 換掉這一處。
- [測試把已知的問題（#44、#64、#72）寫成預期值，之後修正時要改測試] → 這些行為同時寫進 spec，修正它們的 change 以 spec delta 與測試一起修改，是預期的工作。
