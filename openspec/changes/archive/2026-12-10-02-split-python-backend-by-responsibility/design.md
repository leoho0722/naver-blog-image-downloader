## Context

GitHub issue #61 的第二步，屬於 #77「第一層重構」的 Python 部分。兩個 change 的規劃在 2026-12-09 經過一次架構審查，這份 design 已納入審查結果；#61 原文的 `packaging/` 依審查建議改名為 `packager/`（PyPI 有同名的 `packaging` 套件，`src/` 加入匯入路徑後，同名的本地套件會蓋過它）。前一步 `01-cover-python-backend-flows` 已合併（PR #90），封存在 `openspec/changes/archive/2026-12-09-01-cover-python-backend-flows`，它提供：

- `apps/backend/tests/flow_fakes.py`：記憶體 S3（ETag、條件寫入、任意錯誤注入、任一操作之前的回呼、完整請求參數紀錄）、Lambda、擷取與圖片下載替身，以及 S3 與 Lambda 共用的依序事件紀錄；不匯入 `src/` 的任何模組。
- `apps/backend/tests/flow_wiring.py`：唯一的接線處，目前對準 `routes.photos` 三個 store 的 `_s3`、`boto3.client`、`routes.photos.download_images_from_naver_blog` 與 `httpx.AsyncClient`，並有共用任務案例的路徑常數。
- 一般擷取與打包的流程測試，以及改成經由 `app.lambda_handler` 的 AI 測試與路由測試；spec `backend-photo-extraction` 與 `backend-image-packaging` 已寫下目前的行為，包括 S3 錯誤的處理方式、打包 log 的位置與一般任務打包不檢查狀態。
- 流程測試沒有設定 `S3_BUCKET_NAME`：`flow_fakes.expected_bucket_name()` 讀不到環境變數時回傳 `naver-blog-download-jobs`，這同時是 `src/job_store/base.py` 的預設值與正式 bucket 的名稱（`infra/params/prod-photo-storage.json`），CI 也沒有設定這個變數。每個測試模組都先匯入 `flow_wiring` 才匯入後端模組（2026-12-09 對照過）。

目前的程式結構（皆已對照程式）：

- `src/routes/photos.py`（946 行，2026-12-09 以 `wc -l` 量測）：action 分派（`handle_photos`）、一般擷取（`download_images_from_naver_blog`、`_dedup_urls`、`_sort_urls_by_number`）、擷取 worker（`handle_async_worker`）、提交與狀態（`_handle_submit`、`_handle_status`）、打包入口與狀態（`_handle_package`、`_handle_package_status`、`_compute_cache_key`、`_is_package_index`、`_is_valid_package_indices`、`_ai_package_rejection_message`）、AI 圖片主機與網址驗證（`_get_ai_image_hosts`、`_validate_ai_image_url`、`_request_ai_image`）、ZIP 內檔名（`_unique_ai_zip_filenames`、`_compose_ai_filename`，一般任務的檔名規則寫在 `_download_images_async` 的迴圈裡）、併發下載（`_download_images_async`，在函式內 `import httpx`，以 `client_factory or httpx.AsyncClient` 建立用戶端）、打包 worker（`handle_package_worker`，帶只供測試的 `ai_image_hosts`、`client_factory` 關鍵字參數）。提交與打包都以 `boto3.client("lambda")` 在每次派送時建立 Lambda client。
- `src/job_store/`：`BaseStore` 在建構時各自建立 S3 client，bucket 名稱在 `base.py` 載入時讀 `S3_BUCKET_NAME`、沒設定時用 `naver-blog-download-jobs`；讀 JSON 只把 `NoSuchKey` 當成不存在。`JobStore.expire_ai_job_if_needed` 以 ETag 條件寫入收斂逾期的 AI 任務，最多 3 次：衝突後重讀，重讀不到回傳 `None`；3 次都衝突時再讀一次，讀不到回傳 `None`、仍逾期就拋出 `RuntimeError`；`is_ai_job_expired` 與「缺少 ETag」以 `ValueError` 回報格式錯誤。`PackageStore.find_by_cache_key` 讀快取索引時任何 `ClientError` 都算未命中，再照一般規則讀打包文件，要求 `completed` 且 `zip_exists`（任何 `ClientError` 都算不存在）。`LogStore` 以 `jobs/` 前綴寫 log。
- 入口與 worker 對收斂結果的處理：狀態查詢把 `RuntimeError` 對應成 503、`ValueError` 對應成 500、`None` 對應成 404；打包入口與打包 worker 只對 AI 任務收斂，`RuntimeError` 時重讀一次任務，依讀到的狀態選擇拒絕訊息（`failed` 用「已失敗」，其他包括讀不到都用「尚未完成」），`ValueError` 對應成「AI 任務資料格式錯誤，無法打包。」，`None` 對應成 404 或「原始任務不存在或無結果」。
- `src/app.py` 以 if/elif 依 `_worker_type` 分派背景 worker：事件含 `_async_worker` 這個 key 就算背景事件，沒帶 `_worker_type` 時當成 `photos`，不認得的類型直接回傳 `None`。
- 共用任務案例 `apps/backend/tests/fixtures/ai-photo-jobs.json` 由 Python（經 `flow_wiring.py` 的路徑常數）與 Go 的 `loadAIPhotoJobFixtures`（`apps/backend-go/submit_test.go`，要求五個案例名稱都在）讀取；Backend Go CI 監聽 `apps/backend/tests/fixtures/**`，兩份 CI 觸發路徑由 `infra/contract/workflows` 的 `backendCITriggerPaths` 與 `backendGoCIExpectedPaths` 逐項看守。Backend CD 與 Backend Go CD 在對應的 CI 於 `main` 完成後執行，版號沒有變動時略過。

仍在生效的既有決策 `add-go-agent-photo-parser` /「固定 S3 任務契約」（以一份 Go 與 Python 都讀取的 fixture 固定共用格式；Python 的狀態查詢與打包入口在讀到逾期的 AI `processing` 任務時以 ETag 條件寫入 `failed`，競爭後重讀）與 `add-go-agent-photo-parser` /「共用 S3 任務並沿用 Python 打包」照舊成立：這次只搬移 fixture 與程式的位置，不改它們規定的格式與行為。

## Goals / Non-Goals

**Goals:**

- 依職責拆成 `routes`、`workers`、`jobs`、`extraction`、`packager`、`storage`，每個模組只因一種原因修改，模組之間的匯入方向由測試看守。
- S3 讀寫只經過 `storage/s3.py`（唯一匯入 `boto3` 的 S3 部分與 `botocore` 的地方），存放位置只定義在 `storage/keys.py`，並以測試看守。
- `jobs/service.py` 的函式成為任務服務內部 API 的雛形，`packager/service.py` 成為打包服務內部 API 的雛形。
- 共用任務案例搬到 `contracts/job/`，Python 與 Go 的 CI 都在它變動時執行。
- HTTP 回應、背景 worker 事件、Lambda 非同步呼叫的內容、S3 存放位置、文件格式與 S3 錯誤的處理方式完全不變；`01-cover-python-backend-flows` 的替身與測試案例一字不改地通過。

**Non-Goals:**

- 不改任何 spec：這次沒有對外看得到的行為變更。
- 不實作任務服務的 `confirm_dispatch` 與 `claim`（見決策「任務服務雛形只含 Python 現在用到的操作」）。
- 不修正打包 log 的存放位置（#72）；這次只讓它成為 `storage/keys.py` 裡的一個定義。#72 在 Python 這邊只改這一處與 spec，但下列地方也寫了 `jobs/`、`packages/` 前綴，要一起確認：`infra/photo-resources.yaml` 與 `infra/ai-parser.yaml` 的 IAM 權限、`infra/platform/photo-storage.yaml` 的生命週期規則、`apps/backend-go/job_store.go` 的任務文件位置，以及 `infra/contract` 底下檢查這些前綴的契約測試（`shared/photo_resources_test.go`、`aiparser/ai_parser_test.go`、`platform/photo_storage_test.go`）。另外，正式環境的生命週期只有 `jobs/` 一條規則，打包 log 搬到 `packages/` 之後，在正式環境就不會自動刪除，#72 要決定是否補一條規則。
- 不把一般任務與打包狀態的更新改成 ETag 條件寫入：維持先讀再整份寫回，條件寫入屬於 #66 的 complete／fail 設計。
- 不改 `S3_BUCKET_NAME` 沒設定時改用 `naver-blog-download-jobs` 的行為；它集中到 `storage/s3.py` 一處，要改成「缺少就失敗」屬於行為變更，留給之後的 change 決定。
- 不改 #44：`storage/s3.py` 的一般讀取照舊只把 `NoSuchKey` 當成不存在。spec 寫的「不存在回 404」是 S3 回 `NoSuchKey` 時的行為；正式角色沒有 `s3:ListBucket`，實際收到 `AccessDenied` 而回 500，這個差異由 #44 處理。
- 不移除 action 分派（#69）、不統一兩種任務的打包規則（#64）、不改 ZIP 的寫法（#71）。
- 不改 Go 的程式（#62）；Go 只改測試讀取共用案例的路徑、README，以及 `submit.go`、`submit_test.go` 指向 Python 舊位置的註解，不升版。
- 不搬移 `data_models.py`、`helper.py`、`response_builder.py`、`router.py`，也不改 log 的收集方式。
- 不改任何 CloudFormation 模板、參數檔、IAM 權限與 Web。
- 不重畫 `.archify/` 的架構圖（沿用 `move-photo-bucket-to-storage-stack` 的 Non-Goals：CI/CD 對齊第二批完成後一次重畫）。
- 不修改 GitHub issue #61 的內文：`confirm_dispatch`、`claim` 改由 #66 處理的註記由 `01-cover-python-backend-flows` 的 PR 1 負責。

## Decisions

### 任務服務雛形只含 Python 現在用到的操作

依使用者 2026-12-09 的選擇，`jobs/service.py` 這次只提供 Python 實際用到的 `create`、`get`、`complete`、`fail`、`get_packageable` 與 `save_extraction_log`；`confirm_dispatch` 與 `claim` 留給 #66。

- 理由：Python 的一般任務沒有派送確認與認領，這兩個操作只有 Go 使用；#66 會把認領改成 worker 產生的隨機 UUID，照 Go 現行的時間戳記規則移植，到 #66 又要重寫，也會留下正式流程不會呼叫的程式。擷取 log 存在任務的目錄底下，屬於任務的資料，所以由任務服務提供寫入函式，擷取 worker 不直接碰 `jobs/repository.py`。
- 替代方案：照 Go 現行規則移植兩個操作並加測試，但不接進正式流程。不採用，理由同上。

### 模組邊界與依賴方向

依賴只能由上往下：`routes/photos.py` 與各 worker → `jobs/service.py`、`packager/service.py` → `jobs/repository.py`、`packager/repository.py` → `storage/s3.py`、`storage/keys.py`。兩條規則：

- **同一個套件內用自己的 repository，跨套件只經由對方的 service**：只有 `jobs/` 底下的模組可以匯入 `jobs.repository`，只有 `packager/` 底下的模組可以匯入 `packager.repository`；`packager/` 取得任務一律經 `jobs.service`。
- **只有 repository 匯入 `storage`**：`storage.s3` 與 `storage.keys` 只能被 `jobs/repository.py` 與 `packager/repository.py` 匯入。

各模組的職責：

- `routes/photos.py`：解析請求、驗證必填欄位（`blog_url`、`job_id`、`package_id`）、依 action 分派，並且是唯一決定 HTTP 狀態碼與回應形狀的地方；提交時呼叫 `jobs.service.create` 再以 `workers.invoke_async` 派送擷取 worker。
- `workers.py`：`worker(worker_type)` 裝飾器、`dispatch(event)`（沒帶 `_worker_type` 時用 `photos`，不認得的類型回傳 `None`、不寫入也不拋錯）與 `invoke_async(context, worker_type, payload)`。`app.py` 明確匯入 `extraction.naver` 與 `packager.worker` 以觸發註冊，含 `_async_worker` 這個 key 的事件交給 `dispatch`。
- `jobs/`：`repository`（任務文件與擷取 log 的讀寫）與 `service`（任務規則：建立、AI 逾時收斂、可否打包、寫回結果與 log）。
- `extraction/naver.py`：Playwright 擷取、去重與排序，以及註冊為 `photos` 的擷取 worker；結果經 `jobs.service.complete`／`fail` 寫回，log 經 `jobs.service.save_extraction_log` 寫入。
- `packager/`：`selection`（`indices` 格式驗證、快取鍵、依索引選出網址與相簿位置並回報略過的數量）、`filenames`（ZIP 內檔名：一般任務一套、AI 任務一套）、`fetcher`（AI 圖片主機清單、網址與逐跳轉址驗證、併發下載；依 `filenames` 決定每張的檔名）、`archive`（寫出 ZIP 並回傳大小）、`repository`（打包文件、快取索引、ZIP 上傳、存在檢查、下載連結、打包 log）、`service`（快取能否重用、建立並派送打包、查詢打包狀態、拒絕訊息）、`worker`（註冊為 `package` 的打包 worker）。
- `storage/`：`s3.py` 持有唯一的 S3 client 與 bucket 名稱；`keys.py` 是所有存放位置的唯一定義。

搬移時，原本的私有函式成為跨模組的介面，名稱改成不帶底線的公開名稱（例如 `_unique_ai_zip_filenames` → `packager.filenames.unique_ai_zip_filenames`、`_download_images_async` → `packager.fetcher.download_images`）；只在模組內部使用的輔助函式保留底線。

- 理由：每個模組只因一種原因修改，也對應之後拆出的服務：`jobs/` 成為任務服務（#66）、`packager/` 成為打包服務（#65）。拆服務時，跨套件的 service 呼叫會改成 Lambda 呼叫，例外也要改成錯誤代號、加上逾時與重試；這次先把呼叫點集中到 service 的少數函式，讓那時的改動範圍明確，但不宣稱屆時只換呼叫方式。
- 替代方案：`extraction/` 另開 `worker.py`。不採用：擷取 worker 只負責呼叫擷取並寫回結果，依對齊計畫的目標結構放在 `extraction/naver.py`，#69 改成獨立擷取 worker 時再拆。
- 替代方案：打包直接讀 `jobs.repository`。不採用：會繞過 AI 逾時收斂，拆服務後也無法維持。

### S3 唯一出口與存放位置唯一定義

`storage/s3.py` 在模組載入時建立唯一的 S3 client（時間點與現在三個 store 相同，只是從三個變成一個），bucket 名稱照舊在載入時讀 `S3_BUCKET_NAME`、沒設定時用 `naver-blog-download-jobs`。它提供兩種讀取，讓 service 與 repository 不必匯入 `botocore`：

- **一般讀取**：只把 `NoSuchKey` 當成不存在（回傳 `None`），其他 S3 錯誤照舊往外拋（任務、打包文件、狀態查詢都用這種）。
- **寬鬆讀取與存在檢查**：任何 S3 錯誤都當成沒有（快取索引的讀取、ZIP 的存在檢查用這種，維持正式環境沒有 `s3:ListBucket` 時的現況）。

帶 `IfMatch` 的寫入在條件寫入衝突時（錯誤代碼 `PreconditionFailed`、`ConditionalRequestConflict`、`409`、`412`，或 HTTP 狀態 409／412）改拋 `storage.s3` 自己的 `ConditionalWriteConflict`，其他 S3 錯誤照舊往外拋；`jobs.service` 只接這個例外。JSON 一律以 `json.dumps(data, ensure_ascii=False)` 寫入並帶 `ContentType: application/json`；快取索引現在以 `json.dumps` 寫入，內容只有 ASCII 的 `package_id`，改用同一個寫入函式後位元組相同。

`storage/keys.py` 定義六個位置：任務結果 `jobs/{job_id}/{job_id}_results.json`、擷取 log `jobs/{job_id}/{job_id}_logs.json`、打包結果 `packages/{package_id}/{package_id}_results.json`、ZIP `packages/{package_id}/images.zip`、快取索引 `packages/cache/{cache_key}.json`、打包 log `jobs/{package_id}/{package_id}_logs.json`（放錯的位置，註解指向 #72）。

新增 `apps/backend/tests/test_architecture_boundaries.py` 看守：

- `src/` 底下只有 `storage/s3.py` 呼叫 `boto3.client("s3")`，只有 `storage/s3.py` 與 `workers.py` 匯入 `boto3`，只有 `storage/s3.py` 匯入 `botocore`。
- 以 `ast` 解析 `src/` 底下每個 `.py`，收集所有字串常數（排除模組、類別與函式的 docstring），以 `jobs/` 或 `packages/` 開頭的字串只出現在 `storage/keys.py`。
- 匯入方向：只有 `jobs/` 底下的模組匯入 `jobs.repository`、只有 `packager/` 底下的模組匯入 `packager.repository`、只有兩個 repository 匯入 `storage`。
- `src/job_store/` 底下沒有任何 `.py` 檔（不檢查目錄是否存在：本機可能留著沒有被 git 追蹤的 `__pycache__`）。

- 理由：#72 與之後的存放位置調整只需改 `keys.py` 一處；看守讓「唯一」與匯入方向不會在之後的 change 悄悄被打破。以 `ast` 比對字串常數，註解與 docstring 裡提到路徑不會誤判。
- 替代方案：S3 client 改為第一次使用時才建立。不採用：會把 client 建立從 Lambda 初始化階段移到第一個請求，雖然對外看不到，但這次以完全不變為準。
- 替代方案：以正規表示式掃描原始碼找前綴字串。不採用：會命中註解與 docstring，看守容易被放寬。

### 任務規則以具名例外回報，HTTP 對應留在入口

`jobs/service.py` 以具名例外回報規則結果，由呼叫端對應成 HTTP 回應或打包失敗訊息：

- `JobNotFoundError`：任務不存在，或 AI 逾時收斂過程中（衝突後重讀、或 3 次衝突後的最後一次重讀）讀不到任務。
- `JobConflictError`（繼承 `RuntimeError`）：逾時收斂的條件寫入 3 次都被搶先，最後一次重讀仍逾期。只由 `get` 拋出。
- `MalformedJobError`（繼承 `ValueError`）：收斂步驟（逾時判斷、條件寫入與衝突後的重讀）中的任何 `ValueError`，包括 `expires_at` 缺少、是字串或布林值、逾期任務缺少 ETag，以及衝突後重讀時的 JSON 解析錯誤，一律包成這個例外。收斂前的第一次讀取，以及 3 次衝突後為了決定拒絕訊息的那次重讀，照舊不包裝，錯誤原樣往外拋，與現在入口與 worker 只在收斂呼叫外圍接 `ValueError` 的範圍相同。
- `JobNotReadyError`：AI 任務不能打包，只帶已保存的狀態 `status`（`processing`、`failed`、其他狀態，或讀不到時為 `None`），不帶訊息。

兩個查詢函式的分工：

- `get(job_id) -> dict`：狀態查詢用。所有任務都做 AI 逾時收斂（一般任務直接回傳）。讀不到拋 `JobNotFoundError`，可能拋 `JobConflictError`、`MalformedJobError`。
- `get_packageable(job_id) -> dict`：打包入口與打包 worker 用。讀不到拋 `JobNotFoundError`；一般任務照舊不檢查狀態，「有沒有結果」仍由打包 worker 判斷（#64 才改成要求已完成）；AI 任務先收斂：收斂回報讀不到時拋 `JobNotFoundError`；3 次衝突且仍逾期時，重讀一次已保存的任務，拋 `JobNotReadyError(status=<重讀到的狀態或 None>)`；收斂後狀態不是 `completed` 時拋 `JobNotReadyError(status=<狀態>)`；格式錯誤拋 `MalformedJobError`。

拒絕訊息由 `packager/service.py` 的 `rejection_message(status)` 決定（`failed` 用「AI 解析已失敗，無法打包，請重新提交文章。」，其他一律用「AI 解析尚未完成，請稍後再試。」），打包入口與打包 worker 共用同一個函式；「AI 任務資料格式錯誤，無法打包。」也定義在 `packager/service.py`。狀態查詢的訊息（503 的競爭訊息、500 的格式錯誤訊息）留在 `routes/photos.py`。對應關係：

| 例外 | 狀態查詢 | 打包入口 | 打包 worker 的失敗訊息 |
| ---- | -------- | -------- | ---------------------- |
| `JobNotFoundError` | 404 `任務不存在` | 404 `任務不存在` | `原始任務不存在或無結果` |
| `JobConflictError` | 503 競爭訊息 | （不會發生） | （不會發生） |
| `MalformedJobError` | 500 格式錯誤訊息 | 500 `AI 任務資料格式錯誤，無法打包。` | `AI 任務資料格式錯誤，無法打包。` |
| `JobNotReadyError` | （不會發生） | 409 `rejection_message(status)` | `rejection_message(status)` |

- 理由：例外名稱對應 #66 預定的固定錯誤代號（`not_found`、`conflict`、`not_ready`、`invalid`），拆服務時改成錯誤代號；`JobNotReadyError` 只帶狀態，訊息屬於打包的用語，由打包決定。繼承原本的例外型別，萬一有遺漏的 `except RuntimeError`／`except ValueError` 也照舊接得住。兩個查詢函式都以 `JobNotFoundError` 回報讀不到，呼叫端不必同時處理 `None` 與例外。
- 替代方案：照舊拋出 `RuntimeError`、`ValueError`，`get` 讀不到回傳 `None`。不採用：入口要靠內建例外型別猜原因，拆服務時還得再定義一次。
- 替代方案：`JobNotReadyError` 帶訊息。不採用：任務服務會因打包的用語改變而修改。

### 打包服務的介面

`packager/service.py` 對入口提供兩個函式，對 worker 提供一個：

- `request_package(job_id, indices, context) -> PackageRequestResult`：依序 (1) 以 `selection.is_valid_indices` 驗證 `indices`（`None` 代表全部），不合格拋 `InvalidIndicesError`，此時沒有讀取任何 S3；(2) `jobs.service.get_packageable(job_id)`，例外原樣往外拋；(3) 計算快取鍵並查快取，命中回傳 `PackageRequestResult(cached=True, package=<PackageView>)`，帶新產生的預先簽名網址；(4) 未命中時寫入打包文件與快取索引，以 `workers.invoke_async(context, "package", ...)` 派送，回傳 `PackageRequestResult(cached=False, package=<PackageView 的 processing 狀態>)`。缺少 `job_id` 由 `routes/photos.py` 在呼叫前回 400，所以驗證順序照舊是「缺少 `job_id` → `indices` 格式 → 讀任務」。
- `get_status(package_id) -> PackageView`：讀不到拋 `PackageNotFoundError`；`completed` 時帶新產生的預先簽名網址。
- `PackageView` 帶 `package_id`、`status`、`download_url`、`file_count`、`file_size`、`error`，由一個函式從打包文件整理出來，預設值集中在這裡：`file_count`、`file_size` 沒有時為 `0`，`failed` 時的 `error` 沒有時為「打包失敗」。快取命中與 `package_status` 都用同一個整理函式。
- `routes/photos.py` 依 `PackageView` 決定回應：快取命中 200（`package_id`、`status`、`download_url`、`file_count`、`file_size`）、新建立 202（`package_id`、`status`）、`package_status` 依狀態回 200 或 500，欄位與現在相同；`InvalidIndicesError` 對應 400 與現有的格式錯誤訊息，`PackageNotFoundError` 對應 404「打包任務不存在」。

打包 worker（`packager/worker.py`）經 `jobs.service.get_packageable` 取得任務、經 `selection` 選出網址、經 `fetcher` 下載、經 `archive` 寫出 ZIP、經 `packager.repository` 上傳並更新狀態；打包文件不存在時照舊不建立。

- 理由：審查指出原本只寫了「快取能否重用、建立並派送打包、查詢打包狀態」，回傳形狀、預設值與驗證順序不明確時，搬移者會各自決定，容易改到回應內容。
- 替代方案：由 `routes/photos.py` 直接呼叫 `selection.is_valid_indices`。不採用：入口會依賴打包的內部模組；改由 service 先驗證，入口只依賴 service。

### 派送、下載與只供測試的參數

- **Lambda client**：`workers.invoke_async` 照舊在每次派送時以 `boto3.client("lambda")` 建立 client，`FunctionName` 為 `context.invoked_function_arn`、`InvocationType` 為 `Event`，payload 依序是 `_async_worker`、`_worker_type` 與呼叫端的欄位，與現在兩處派送產生的 JSON 相同。`flow_wiring.py` 以替換 `boto3.client` 接上的 Lambda 替身因此不必改。
- **httpx**：`packager/fetcher.py` 照舊在函式內 `import httpx`，並以 `httpx.AsyncClient` 這個屬性取得類別（不寫 `from httpx import AsyncClient`），讓 `flow_wiring.py` 替換 `httpx.AsyncClient` 的接法繼續有效，也不把 `httpx` 的載入時間移到 Lambda 初始化。
- **只供測試的參數**：`packager.fetcher.download_images` 保留 `ai_image_hosts` 與 `client_factory` 關鍵字參數，因為 `test_ai_image_download.py` 的純函式測試直接傳入它們；打包 worker 不再提供 `ai_image_hosts`、`client_factory`，狀態查詢不再提供 `now`——`01-cover-python-backend-flows` 之後已沒有測試使用它們，流程測試改以替換 `time.time` 與 `httpx.AsyncClient` 控制。移除前以 `git grep -n "client_factory=\|ai_image_hosts=\|now=" -- apps/backend/tests` 確認只剩純函式測試的呼叫。
- **一般任務的檔名**：一般任務的檔名規則從下載迴圈抽成 `packager.filenames.regular_zip_filename(url, position)`（`position` 是這次選取範圍內從 1 起算的位置），與 AI 任務的 `unique_ai_zip_filenames` 並列；`fetcher` 依任務種類呼叫其中一個。

- 理由：審查指出這三處若在搬移時「順手整理」，會改變 client 建立時間、讓接線失效，或留下沒有人使用的參數；一般任務的檔名規則現在只在迴圈裡，抽出來才能讓 `filenames` 成為檔名的唯一出處，#64 統一規則時也只改這裡。

### 搬移前讓流程測試使用非預設的 bucket 名稱

在任何搬移之前先以一個 commit 補上這個看守：`flow_wiring.py` 在匯入後端（`import app`）之前，把 `S3_BUCKET_NAME` 直接設成一個不同於 `naver-blog-download-jobs` 的測試名稱。`flow_fakes.py` 不改，`expected_bucket_name()` 會讀到同一個名稱；後端程式不改。

- 理由：bucket 名稱的讀取會在第 1 批從 `job_store/base.py` 搬到 `storage/s3.py`。測試沿用預設值時，搬移中讀錯變數名或寫死預設值，後端用的名稱仍與 `expected_bucket_name()` 相同，`assert_single_bucket` 照樣通過；部署到測試環境後，函式卻會改用正式 bucket 的名稱。改用非預設名稱後，這兩種錯誤都會讓 bucket 斷言失敗。設定放在 `flow_wiring.py`，因為它是搬移期間唯一允許改動的接線檔，而且每個測試模組都先匯入它才匯入後端。這個缺口是 `01-cover-python-backend-flows` 封存前的 `/spectra-review` 找到的。
- 直接指定而不用 `setdefault`：開發者的環境若已把 `S3_BUCKET_NAME` 設成預設名稱，`setdefault` 會讓看守悄悄失效。
- 替代方案：在 `flow_fakes.py` 設定。不採用：搬移期間 `flow_fakes.py` 必須一字不改，才能當作行為不變的證據。在 CI 設定環境變數也不採用：本機與 devcontainer 執行時看守就不存在。

### 依職責分批搬移，每一批都能通過測試

完成上一個決策的看守之後，依「先加新形式、再遷移、最後移除舊形式」分批，每一批一個 commit：

1. 建立 `storage/`，三個舊 store 改經它讀寫；`flow_wiring.py` 改對準 `storage.s3` 的 client。
2. 建立 `workers.py`，`app.py` 與兩處派送改用它。
3. 建立 `jobs/`，入口與 worker 改用 `jobs.service`。
4. 建立 `extraction/naver.py`，`app.py` 匯入它以註冊擷取 worker；`flow_wiring.py` 改對準 `extraction.naver` 的擷取函式。
5. 建立 `packager/` 的純函式模組（`selection`、`filenames`、`fetcher`、`archive`），`test_ai_image_download.py` 的純函式測試改從新位置匯入。
6. 建立 `packager/` 的 `repository`、`service`、`worker`，`app.py` 匯入 `packager.worker`，`routes/photos.py` 只留入口。
7. 移除 `job_store/`，加上 `test_architecture_boundaries.py`。

每一批結束時完整測試都通過，並在該批的 commit 前執行一次。

- 理由：每一批都能單獨審查與回退，出錯時容易定位是哪一批改變了行為；一批一個 commit，PR 審查時可以逐批看。
- 替代方案：一次搬完再跑測試。不採用：失敗時難以分辨是哪一個模組的搬移造成。

### 測試只改接線，證明行為不變

相對於 `01-cover-python-backend-flows` 合併後的 `main`，測試目錄只允許四種改動：

- `flow_wiring.py` 的接線（對準的模組與屬性、共用任務案例的路徑常數、匯入後端前設定的測試用 bucket 名稱）。
- `test_ai_image_download.py` 純函式測試的匯入位置，以及隨之改變的模組與函式名稱（`photos._unique_ai_zip_filenames` → `filenames.unique_ai_zip_filenames` 這類），斷言與測試資料不變。
- 新增的 `test_architecture_boundaries.py`。
- 搬走的 `fixtures/ai-photo-jobs.json`（以 `git mv` 原樣搬到 `contracts/job/cases.json`）。

`flow_fakes.py` 與其他測試模組一字不改。測試名稱清單除新增的看守外必須與 `main` 相同。

- 理由：替身與測試案例一字不改地通過，才是行為不變的證據；搬移時順手改測試或放寬替身會讓證據失效。替身與接線分檔，就是為了讓這條規則能以 `git diff` 機械地檢查。

### 共用任務案例原樣搬到 contracts/job/cases.json

以 `git mv` 把 `apps/backend/tests/fixtures/ai-photo-jobs.json` 搬到 `contracts/job/cases.json`，內容一字不改；新增 `contracts/job/README.md`，說明格式、五個案例的名稱與用途、讀取它的測試、「兩個後端的 CI 都會在它變動時執行」，並說明它和 `infra/contract/` 的差別：`contracts/job/` 是兩個後端共用的資料格式案例，`infra/contract/` 是檢查模板與 workflow 一致性的 Go 測試。Python 改 `flow_wiring.py` 的路徑常數，Go 改 `loadAIPhotoJobFixtures` 的路徑。觸發路徑：

- Backend CI 的 push 與 pull_request 都加入 `contracts/job/**`（接在 `apps/backend/**` 之後），`backendCITriggerPaths` 同步，並加入 `contracts/job/cases.json` 的觸發樣本。
- Backend Go CI 的兩組路徑把 `apps/backend/tests/fixtures/**` 換成 `contracts/job/**`，`backendGoCIExpectedPaths` 同步，並加入 `contracts/job/cases.json` 的觸發樣本。
- `infra/README.md` 說明：只改 `contracts/job/` 的 PR 合併後，兩個後端的 CI 都會執行，兩個 CD 接著執行並因版號沒變而略過。

- 理由：契約不屬於任何一個後端；Python 測試在 `apps/backend` 執行時以 repo 根目錄的相對路徑讀取，CI 的 checkout 是整個 repo。
- 替代方案：檔名保留 `ai-photo-jobs.json`。不採用：案例包含沒有 AI 欄位的舊任務，而且 #66 會在同一個目錄記錄操作與棄用狀態，`cases.json` 較中立。

### 版號：Python patch，Go 不升版

在 `apps/backend` 執行 `uv version --bump patch`（`2.0.4` → `2.0.5`，同時更新 `uv.lock`）。Go 只改 `submit_test.go`、README 與 `submit.go` 的註解，程式行為不變，不升版；Backend Go CD 依既有規則略過。

- 理由：依根目錄 CLAUDE.md，不影響正式使用者的重構屬於 patch；Python 的正式程式改了，要部署才算完成。

## Implementation Contract

**對外行為（全部不變）：**

- `POST /api/photos` 四種 action 的 HTTP 狀態碼、回應 body 與錯誤訊息文字，以及驗證順序。
- 背景 worker 事件 `{"_async_worker": true, "_worker_type": "photos", "job_id", "blog_url"}` 與 `{"_async_worker": true, "_worker_type": "package", "package_id", "job_id", "indices"}`，以 `InvocationType: "Event"` 呼叫 `context.invoked_function_arn`；含 `_async_worker` 這個 key 就算背景事件，不認得的 `_worker_type` 被忽略。
- 「S3 唯一出口與存放位置唯一定義」列出的六個位置與各自的文件欄位、寫入先後順序；預先簽名的下載連結有效 3600 秒，每次重新產生。
- 任務與打包狀態的更新照舊是先讀再整份寫回、文件不存在時不建立；AI 逾時收斂照舊以 ETag 條件寫入、最多 3 次，競爭後重讀。
- 一般讀取遇到 `NoSuchKey` 以外的 S3 錯誤照舊往外拋；讀快取索引與檢查 ZIP 遇到任何 S3 錯誤照舊視為快取未命中。

**介面：**

- `storage.keys`：六個以 id 產生 key 的函式，名稱表達用途（任務結果、擷取 log、打包結果、ZIP、快取索引、打包 log）。
- `storage.s3`：一般讀取 JSON（`NoSuchKey` 回 `None`）、一般讀取 JSON 與 ETag、寬鬆讀取 JSON（任何 S3 錯誤回 `None`）、寫 JSON、帶 `IfMatch` 寫 JSON（衝突拋 `ConditionalWriteConflict`）、上傳檔案、寬鬆的存在檢查、產生預先簽名的 GET 網址。
- `workers`：`worker(worker_type)`、`dispatch(event)`、`invoke_async(context, worker_type, payload)`。
- `jobs.service`：`create(blog_url) -> str`、`get(job_id) -> dict`、`complete(job_id, result)`、`fail(job_id, result)`、`get_packageable(job_id) -> dict`、`save_extraction_log(job_id, logs)`，以及四個具名例外。
- `extraction.naver`：`download_images_from_naver_blog(blog_url) -> DownloadResult` 與註冊為 `photos` 的 worker。
- `packager.service`：`request_package(job_id, indices, context) -> PackageRequestResult`、`get_status(package_id) -> PackageView`、`rejection_message(status) -> str`、`InvalidIndicesError`、`PackageNotFoundError`。
- `packager.selection`、`packager.filenames`、`packager.fetcher`、`packager.archive`：依決策「模組邊界與依賴方向」與「派送、下載與只供測試的參數」。
- `packager.worker`：註冊為 `package` 的 worker。
- `routes.photos`：`handle_photos`（`@route("/api/photos", method="POST")`）與各 action 的處理函式。

**驗收：**

- 在 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests -v` 全部通過，測試名稱清單除 `test_architecture_boundaries` 外與 `main` 相同。
- 搬移開始前，在不提交的工作區暫時把 `src/job_store/base.py` 讀取 bucket 名稱的地方改成寫死 `naver-blog-download-jobs`，`test_extraction_flow` 與 `test_packaging_flow` 的 bucket 斷言失敗；確認後還原。
- `git diff -M100% --summary main -- apps/backend/tests contracts` 顯示 `apps/backend/tests/fixtures/ai-photo-jobs.json` 以 100% 相同的內容改名為 `contracts/job/cases.json`；`git diff --stat main -- apps/backend/tests` 只列出 `flow_wiring.py`、`test_ai_image_download.py`、`test_architecture_boundaries.py` 與搬走的 fixture，`flow_fakes.py` 沒有出現。
- `git ls-files apps/backend/src/job_store` 沒有輸出；`git grep -n "job_store/\|from job_store\|import job_store" -- apps/backend apps/backend-go` 沒有輸出；`git grep -n "tests/fixtures\|ai-photo-jobs" -- apps .github infra contracts` 沒有輸出。
- `uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 通過。
- `apps/backend-go` 的 `go test -race -count=1 ./...` 與 `infra/contract` 的 `go test -race -count=1 ./workflows` 通過。
- 測試環境演練（合併前）：以 Deploy Test 部署這個分支，實際跑一次一般擷取（提交 → 輪詢 → 打包全部 → `package_status` → 下載 ZIP）與一次 AI 任務的打包，列出 `jobs/{id}/` 與 `packages/{id}/` 底下的 key，確認位置與部署前相同。
- 正式環境確認（合併後）：以正式 API 跑一次一般擷取，並以一組沒打包過的選取範圍送出打包，確認回 202 而不是 500（正式角色沒有 `s3:ListBucket`，這是寬鬆讀取唯一能被實際驗證的地方），之後 `package_status` 回 `completed` 並能下載 ZIP。

**範圍邊界：** 只動 `apps/backend` 的程式、測試接線與文件、`apps/backend-go` 讀取共用案例的路徑、README 與指向 Python 舊位置的註解、兩個 CI workflow 的觸發路徑與它們的看守、`infra/README.md` 的觸發路徑說明，以及新增的 `contracts/job/`。

## Risks / Trade-offs

- [worker 模組沒被匯入就不會註冊，背景事件被靜默略過] → `app.py` 明確匯入兩個 worker 模組；流程測試經由 `app.lambda_handler` 執行兩種 worker，註冊漏掉時測試會失敗。
- [搬移時改到 JSON 的序列化方式（`ensure_ascii`、欄位）或 Lambda payload] → 流程測試逐一比對每個 S3 位置寫入的 JSON、請求參數與 Lambda 收到的事件。
- [搬移時把寬鬆讀取改成一般讀取，正式環境每個沒有快取的打包都回 500，而測試環境照常] → `01-cover-python-backend-flows` 的流程測試在讀快取索引時注入 `AccessDenied`、檢查 ZIP 時注入 403，驗證兩者都算快取未命中；合併後的正式環境確認實際送出一次沒有快取的打包。
- [搬移 bucket 名稱的讀取時讀錯變數名或寫死預設值；預設值就是正式 bucket 的名稱，測試照樣通過] → 搬移前先讓流程測試使用非預設的 bucket 名稱，並以暫時寫死預設值確認 bucket 斷言會失敗。
- [具名例外漏接某條 `ValueError` 路徑，原本回 500 的請求變成未處理的例外] → `jobs.service` 把收斂步驟中所有 `ValueError` 包成 `MalformedJobError`，包裝範圍與現在入口和 worker 接 `ValueError` 的範圍相同；既有的格式錯誤與持續競爭測試（缺少、字串、布林的 `expires_at`；條件寫入一直被搶先後重讀為 `processing`、`failed` 或讀不到）都經過入口與 worker。
- [PR 的 diff 仍大，AI 審查輪數不收斂] → 依既有做法先定合併門檻：只修影響部署或維運的問題，看守加強與覆蓋補強移到後續 change；一批一個 commit 方便逐批審查。
- [CI 觸發路徑改錯，共用案例變動時某一邊的 CI 沒跑] → 兩份看守清單同步更新，並各加 `contracts/job/cases.json` 的觸發樣本。

## Migration Plan

1. 前提：`01-cover-python-backend-flows` 已合併（PR #90）。
2. 合併前完成測試環境演練（見 Implementation Contract 的驗收）。
3. 合併：Backend CD 部署 `2.0.5` 並建立 `backend-v2.0.5` tag 與 Release；合併後確認 tag 與 Release 已產生，並完成正式環境確認（一般擷取與一次沒有快取的打包）。Backend Go CD 略過。
4. 回復：存放位置與文件格式都沒變，沒有資料要遷移；依 `infra/README.md`「回復與緊急程序」的標準回復，以新的 patch 版號部署 revert 後的 commit。
