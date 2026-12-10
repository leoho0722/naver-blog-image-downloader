# Backend 開發指引

> API 介面、環境變數與 CI/CD 摘要請參閱 [README.md](README.md)。
> 基礎設施與部署（CloudFormation 模板、參數檔、回復程序、發版檢查清單）請參閱 monorepo root 的 [infra/README.md](../../infra/README.md)。
> 共用規範（正體中文註解、Conventional Commits、版號管理、Spectra SDD）請參閱 monorepo root [CLAUDE.md](../../CLAUDE.md)。

## 專案概述

Naver Blog 工具 API，部署於 AWS Lambda（容器映像模式）。透過模組化路由架構提供 API 端點，目前只有 `/api/photos`。

## 程式結構

所有原始碼位於 `src/`，測試檔案位於 `tests/`。

### 路由層

- `src/app.py` — Lambda 入口點 `lambda_handler`：含 `_async_worker` 的事件交給 `workers.dispatch`，其餘依 API Gateway v2 的 `rawPath` 與 method 交給路由器。明確匯入 `extraction.naver` 與 `packager.worker`，觸發它們的 worker 註冊；漏掉匯入時，背景事件會被靜默略過
- `src/router.py` — 輕量級路由器（`@route` 裝飾器、`dispatch()`、`extract_route_info()`）
- `src/routes/` — 路由模組套件，只負責請求解析、必填欄位驗證、action 分派與 HTTP 回應
  - `__init__.py` — 匯入所有路由模組，觸發 `@route` 裝飾器註冊
  - `photos.py` — `/api/photos`（POST）：依 action 分派，並驗證各 action 的必填欄位（`blog_url`、`job_id`、`package_id`）；任務規則交給 `jobs.service`，打包規則交給 `packager.service`

### 背景 worker

- `src/workers.py` — 背景 worker 的註冊、分派與非同步自呼叫
  - `worker(worker_type)`：裝飾器，把函式註冊為指定類型的 worker；同一類型重複註冊會拋出 `ValueError`
  - `dispatch(event)`：依 `_worker_type` 找到註冊的函式執行；沒帶時當成 `photos`，不認得的類型直接忽略
  - `invoke_async(context, worker_type, payload)`：讓這支 Lambda 函式以非同步方式（`InvocationType: Event`）呼叫自己，把 worker 排進背景執行
- 目前註冊的 worker：`photos`（`extraction/naver.py`）、`package`（`packager/worker.py`）

### 任務服務 `jobs/`

- `src/jobs/repository.py` — 任務文件與擷取 log 的讀寫，只負責「放在哪裡、怎麼讀寫」，不含任務規則
- `src/jobs/service.py` — 任務規則：建立任務、AI 任務逾時收斂、判斷能不能打包、寫回結果與 log。規則結果以四個具名例外回報，由呼叫端對應成 HTTP 回應或打包失敗訊息
  - `JobNotFoundError`：任務不存在（收斂過程中讀不到也算）
  - `JobConflictError`（`RuntimeError`）：逾期收斂的條件寫入連續被搶先，只由 `get` 拋出
  - `MalformedJobError`（`ValueError`）：任務的 AI 欄位格式錯誤，無法判斷是否逾期
  - `JobNotReadyError`：任務還不能打包（尚未完成或已失敗），AI 任務與一般任務都會拋出；只帶已保存的狀態與是否為 AI 任務（`is_ai`），訊息由打包決定

### 擷取 `extraction/`

- `src/extraction/naver.py` — Naver Blog 一般擷取：Playwright 擷取、去重、依編號排序，以及註冊為 `photos` 的擷取 worker。結果經 `jobs.service.complete`／`fail` 寫回，log 經 `jobs.service.save_extraction_log` 寫入

### 打包服務 `packager/`

- `src/packager/selection.py` — `indices` 格式驗證、快取鍵（SHA-256 前 16 字元）、依索引選出網址與相簿位置
- `src/packager/filenames.py` — ZIP 內檔名：所有任務共用一套規則（`unique_zip_filenames`），無法使用原始檔名時以相簿位置命名為 `photo_<位置>.jpg`
- `src/packager/fetcher.py` — 核准圖片主機清單（環境變數 `IMAGE_HOSTS`，上限為三個主機：`postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net`、`blogfiles.pstatic.net`）、網址與逐跳轉址驗證（所有任務）、被擋主機的 JSON 紀錄、併發下載
- `src/packager/archive.py` — 把下載好的圖片寫成 ZIP，回傳檔案大小
- `src/packager/repository.py` — 打包文件、快取索引、ZIP 上傳與存在檢查、預先簽名下載連結、打包 log
- `src/packager/service.py` — 快取能否重用、建立並派送打包、查詢打包狀態、不能打包時的拒絕訊息（`rejection_message`，依任務種類與狀態共四種）
- `src/packager/worker.py` — 註冊為 `package` 的打包 worker，只負責串起流程：取任務、選圖、下載、寫 ZIP、上傳、更新狀態

跨套件取得任務一律經 `jobs.service`，不直接讀 `jobs.repository`，否則會繞過 AI 任務的逾時收斂。

### 儲存 `storage/`

- `src/storage/s3.py` — 唯一的 S3 出口：唯一的 S3 client 與 bucket 名稱（讀 `S3_BUCKET_NAME`，沒設定時用 `naver-blog-download-jobs`）
  - 一般讀取：只把 `NoSuchKey` 當成不存在，其他錯誤照常往外拋
  - 寬鬆讀取與存在檢查：任何 S3 錯誤都當成沒有，給快取索引與 ZIP 存在檢查用
  - 條件寫入：帶 `IfMatch`，條件衝突時拋出 `ConditionalWriteConflict`
- `src/storage/keys.py` — 所有 S3 存放位置的唯一定義（見下方「存放位置」）

### 共用基礎設施

- `src/data_models.py` — `JobStatus`、`PackageStatus`、`PhotoAction` enum，`DownloadResult` dataclass
- `src/helper.py` — 工具函式（debug 輸出、log 收集 `get_logs`／`clear_logs`、時間計算、不受 `DEBUG_MODE` 控制的 JSON 事件紀錄 `log_event`）
- `src/response_builder.py` — HTTP 回應格式建構（含 CORS headers）

### 模組依賴方向

依賴只能由上往下：routes／worker → service → repository → storage。

- 同一個套件內用自己的 repository；跨套件只經由對方的 service
- 只有 `jobs/repository.py` 與 `packager/repository.py` 可以匯入 `storage`
- 只有 `workers.py` 與 `storage/s3.py` 可以匯入 `boto3`；只有 `storage/s3.py` 可以匯入 `botocore` 並呼叫 `boto3.client("s3")`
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
| 打包 log | `jobs/{package_id}/{package_id}_logs.json`（放錯的位置，由 #72 處理） |

- S3 一般讀取只把 `NoSuchKey` 當成不存在。正式角色沒有 `s3:ListBucket`，讀快取索引（GetObject）時收到 `AccessDenied`，ZIP 的存在檢查（HeadObject，沒有回應內容）收到 403；兩者都寬鬆處理、當成沒有，不能只認 `NoSuchKey`

### 部署

後端沒有手動部署腳本，也沒有 Makefile 部署目標。所有 AWS 資源都由 `infra/` 的 CloudFormation 模板定義：

- **正式**：合併到 `main` 後由 Backend CD 經 CloudFormation 部署（OIDC 取得部署角色，只更新 `prod-photo-resources`）。API Gateway（`prod-api-gateway`）由 Platform CD 部署。
- **測試**：手動觸發 Deploy Test workflow，輸入要部署的分支或 commit；模板與參數檔一律取自 `main`。
- **帳戶基礎 stack**：本機以暫時啟用的 `naver-prod-deployer` 部署，不由 CD 部署。
- 函式的記憶體、逾時、環境變數與 IAM 權限以 `infra/photo-resources.yaml` 為唯一來源；不要在主控台或用 AWS CLI 手動修改，下次部署會被蓋回。要改就改模板。
- 後端程式、photo-resources 模板（`infra/photo-resources.yaml`）或它的正式參數檔（`infra/params/prod-photo-resources.json`）有變動，都要 bump `pyproject.toml` 的 `project.version`，否則 Backend CD 只會略過並以 notice 列出尚未部署的變更，不會部署。API Gateway 的模板（`infra/platform/api-gateway.yaml`）或它的正式參數檔（`infra/params/prod-api-gateway.json`）有變動，要 bump `infra/platform/VERSION`，由 Platform CD 部署，不必 bump 後端版號。兩條 CD 只套用正式參數檔：只改測試參數檔（`infra/params/test-*.json`）時，合併到 `main` 後以 Deploy Test 套用到測試環境（Deploy Test 的模板與參數檔一律取自 `main`），不必 bump 正式版號。改版號請在 `apps/backend` 執行 `uv version --bump patch`（或 `minor`、`major`），它會一併更新 `uv.lock` 裡記錄的專案版號；手動改了 `pyproject.toml` 的版號就要接著執行 `uv lock`，否則 CI 的 `uv sync --locked` 會失敗（`tests/test_build_config_versions.py` 也會檢查兩邊的版號是否相同）。
- 新增或調整路由時，Lambda 的路由在 `src/routes/`，API Gateway 的路由與呼叫權限在 `infra/platform/api-gateway.yaml`，兩個檔案都要改，兩個版號也都要 bump（後端 `pyproject.toml` 與 `infra/platform/VERSION`）。要照順序分成兩個 PR：先合併並發布後端（handler 上線），確認 Backend CD 部署成功後，再以另一個 PR bump 平台版號加路由（規則見 `infra/README.md` 的「三條發版線的部署順序」；同一個 PR 同時 bump 兩個版號時，兩條 CD 同時執行、不保證順序）。

### 測試

- `tests/api.http` — REST Client API 測試檔（變數從 `.env` 讀取）
- `tests/flow_fakes.py` — 流程測試的替身（記憶體 S3、Lambda、擷取與圖片下載），不匯入後端任何模組
- `tests/flow_wiring.py` — 流程測試的接線處：匯入後端前先把 `IMAGE_HOSTS` 設為正式模板的三個主機；把替身接到後端模組的 mock 都集中在這裡；共用任務案例的路徑 `SHARED_JOB_CASES_PATH` 指向 repo 根目錄的 `contracts/job/cases.json`。`test_routes.py` 與 `test_ai_image_download.py` 會直接匯入後端模組，搬移時要一併更新它們的 import
- `tests/test_architecture_boundaries.py` — 模組邊界看守（S3 出口、存放位置、匯入方向）

## 路由架構

### 路由分派流程（`src/app.py:lambda_handler`）

1. **非同步 worker**：event 含 `_async_worker` 標記 → 交給 `workers.dispatch`，依 `_worker_type` 執行註冊的 worker（沒帶時當成 `photos`，不認得的類型忽略）
2. **Path-based routing**：從 API Gateway v2 event 的 `rawPath`（自動移除 stage 前綴）+ `method` 查找 `@route` 註冊的 handler
3. 無匹配路由 → 回傳 404

### API Routes

| 路徑            | 方法 | 說明                                | 模式             |
| --------------- | ---- | ----------------------------------- | ---------------- |
| `/api/photos`   | POST | 圖片擷取（action: download/status）與圖片打包（action: package/package_status） | 非同步 + Polling |

### 新增路由方式

1. 建立 `src/routes/new_feature.py`，以 `@route("/api/path", method="METHOD")` 裝飾 handler
2. 在 `src/routes/__init__.py` 中匯入新模組

新增背景 worker：以 `@worker("<類型>")` 註冊，並在 `src/app.py` 匯入該模組（沒匯入就不會註冊，背景事件會被靜默略過）。

### `/api/photos` 核心流程（非同步 + Polling）

1. **提交**（`action: "download"`）：建立任務（`jobs.service.create`）→ Lambda 非同步自呼叫（`_worker_type: "photos"`）→ 回傳 HTTP 202 + `job_id`
2. **背景執行**（`extraction/naver.py`）：Playwright Chromium 擷取圖片 → 結果與 debug log 寫入 S3
   - 訪問 blog URL → 手機版自動切換桌面版
   - 進入 `mainFrame` iframe → 定位 `img.se-image-resource.egjs-visible`
   - 直接從元素的 `data-lazy-src`（優先）或 `src` 屬性提取縮圖 URL
   - 替換 `?type=` 參數為 `w3840` 取得最高解析度原圖
   - 去重 → 按檔名編號遞增排序
   - debug log 儲存至 S3（`jobs/{job_id}/{job_id}_logs.json`）
3. **輪詢**（`action: "status"`）：以 `job_id` 查詢任務（`jobs.service.get`）→ 回傳任務狀態與結果

### `/api/photos` 圖片打包流程（Web 端下載用）

瀏覽器因 CORS 限制無法直接從 Naver CDN `fetch()` 圖片。後端提供打包服務，將圖片下載、打包為 ZIP 後上傳 S3，回傳 pre-signed URL 供瀏覽器下載。

1. **提交**（`action: "package"`）：`routes/photos.py` 先檢查 `job_id` 必填（缺少回 400），再交給 `packager.service.request_package`：驗證 indices（格式錯誤回 400）→ `jobs.service.get_packageable`（所有任務都需已完成，否則拋 `JobNotReadyError`，入口回 409 並帶 `packager.service.rejection_message` 的訊息，不查快取、不建立打包、不派送 worker）→ 計算 cache key（SHA-256(job_id + indices)）→ 命中時回 200 並帶新產生的 download_url；未命中時建立打包文件與快取索引並派送 worker（`_worker_type: "package"`）→ HTTP 202 + `package_id`
2. **背景執行**（`packager/worker.py`）：`fetcher.download_images` 以 `httpx.AsyncClient` 併發下載圖片至暫存目錄 → `archive.write_zip` 打包 → `repository.upload_zip` 上傳至 S3 `packages/{package_id}/images.zip` → `repository.update_package` 更新打包狀態（file_count、file_size、download_url）
   - 任務未完成：worker 讀到未完成的任務時，以和入口相同的訊息（`rejection_message`）把打包標成 `failed`，不下載任何圖片
   - 圖片主機檢查（所有任務，一般與 AI 任務一視同仁）：只向 `IMAGE_HOSTS` 核准主機的 HTTPS 網址發請求，不帶帳密、不帶連接埠；轉址逐跳檢查，最多 4 次（`IMAGE_MAX_REDIRECTS`）。被擋的照片算下載失敗，部分失敗照常完成
   - `IMAGE_HOSTS` 缺少或不合法（空白、重複，或含三個核准主機以外的主機）：打包標成 `failed`，不發出任何下載請求
   - 被擋時以 `helper.log_event` 印出一行 JSON：`{"event": "image_host_blocked", "package_id", "job_id", "parser": "ai"|"regular", "stage": "url"|"redirect", "scheme", "host"}`，不受 `DEBUG_MODE` 影響，同一筆也寫進打包 log（多一個 `timestamp`）；可用 CloudWatch Logs Insights 以 `event = "image_host_blocked"` 篩選
   - 部落客嵌入的外部網站圖片（例如 `www.revu.net` 的業配聲明圖）依設計被擋，不會出現在 ZIP
3. **輪詢**（`action: "package_status"`）：以 `package_id` 查詢打包文件（`packager.service.get_status`）→ 回傳打包狀態，completed 時附上新產生的 pre-signed URL（有效期 1 小時）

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
