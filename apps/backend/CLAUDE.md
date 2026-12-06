# Backend 開發指引

> API 介面、環境變數與 CI/CD 摘要請參閱 [README.md](README.md)。
> 基礎設施與部署（CloudFormation 模板、參數檔、回復程序、發版檢查清單）請參閱 monorepo root 的 [infra/README.md](../../infra/README.md)。
> 共用規範（正體中文註解、Conventional Commits、版號管理、Spectra SDD）請參閱 monorepo root [CLAUDE.md](../../CLAUDE.md)。

## 專案概述

Naver Blog 工具 API，部署於 AWS Lambda（容器映像模式）。透過模組化路由架構提供 API 端點，目前只有 `/api/photos`。

## 程式結構

所有原始碼位於 `src/`，測試檔案位於 `tests/`。

### 路由層

- `src/app.py` — Lambda 入口點 `lambda_handler`，路由分派（async worker → path-based routing）
- `src/router.py` — 輕量級路由器（`@route` 裝飾器、`dispatch()`、`extract_route_info()`）
- `src/routes/` — 路由模組套件
  - `__init__.py` — 匯入所有路由模組，觸發 `@route` 裝飾器註冊
  - `photos.py` — `/api/photos`（POST）：圖片擷取（Playwright 爬取 + 非同步任務模式）

### 共用基礎設施

- `src/data_models.py` — `JobStatus`、`PackageStatus`、`PhotoAction` enum，`DownloadResult` dataclass
- `src/job_store/` — S3 儲存套件（OOP 架構）
  - `base.py` — `BaseStore`（ABC）：S3 CRUD 抽象介面（`_put_json`、`_get_json`、`_build_key`、`_file_suffix`）
  - `job.py` — `JobStore(BaseStore)`：任務 CRUD（`create_job`、`update_job`、`get_job`）
  - `log.py` — `LogStore(BaseStore)`：debug log 儲存（`save_logs`）
  - `package.py` — `PackageStore(BaseStore)`：打包任務 CRUD + pre-signed URL 產生 + 快取索引查詢（`create_package`、`update_package`、`get_package`、`generate_download_url`、`find_by_cache_key`、`upload_zip`）
  - S3 key 格式：`jobs/{job_id}/{job_id}_results.json`、`jobs/{job_id}/{job_id}_logs.json`、`packages/{package_id}/{package_id}_results.json`、`packages/{package_id}/images.zip`、`packages/cache/{cache_key}.json`
- `src/helper.py` — 工具函式（debug 輸出、log 收集 `get_logs`/`clear_logs`、時間計算）
- `src/response_builder.py` — HTTP 回應格式建構（含 CORS headers）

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

## 路由架構

### 路由分派流程（`src/app.py:lambda_handler`）

1. **非同步 worker**：event 含 `_async_worker` 標記 → 依 `_worker_type` 分派至對應模組的 worker
2. **Path-based routing**：從 API Gateway v2 event 的 `rawPath`（自動移除 stage 前綴）+ `method` 查找 `@route` 註冊的 handler
3. 無匹配路由 → 回傳 404

### API Routes

| 路徑            | 方法 | 說明                                | 模式             |
| --------------- | ---- | ----------------------------------- | ---------------- |
| `/api/photos`   | POST | 圖片擷取（action: download/status）與圖片打包（action: package/package_status） | 非同步 + Polling |

### 新增路由方式

1. 建立 `src/routes/new_feature.py`，以 `@route("/api/path", method="METHOD")` 裝飾 handler
2. 在 `src/routes/__init__.py` 中匯入新模組

### `/api/photos` 核心流程（非同步 + Polling）

1. **提交**（`action: "download"`）：建立 S3 job → Lambda 非同步自呼叫（`_worker_type: "photos"`）→ 回傳 HTTP 202 + `job_id`
2. **背景執行**：Playwright Chromium 擷取圖片 → 結果與 debug log 寫入 S3
   - 訪問 blog URL → 手機版自動切換桌面版
   - 進入 `mainFrame` iframe → 定位 `img.se-image-resource.egjs-visible`
   - 直接從元素的 `data-lazy-src`（優先）或 `src` 屬性提取縮圖 URL
   - 替換 `?type=` 參數為 `w3840` 取得最高解析度原圖
   - 去重 → 按檔名編號遞增排序
   - debug log 儲存至 S3（`jobs/{job_id}/{job_id}_logs.json`）
3. **輪詢**（`action: "status"`）：以 `job_id` 查詢 S3 → 回傳任務狀態與結果

### `/api/photos` 圖片打包流程（Web 端下載用）

瀏覽器因 CORS 限制無法直接從 Naver CDN `fetch()` 圖片。後端提供打包服務，將圖片下載、打包為 ZIP 後上傳 S3，回傳 pre-signed URL 供瀏覽器下載。

1. **提交**（`action: "package"`）：驗證 job_id → 計算 cache key（SHA-256(job_id + indices)）→ 檢查快取 → 命中回傳 HTTP 200 + 現有 download_url；未命中建立 PackageStore 任務 → Lambda 非同步自呼叫（`_worker_type: "package"`）→ HTTP 202 + `package_id`
2. **背景執行**：以 `httpx.AsyncClient` 併發下載圖片至 `/tmp` → `zipfile` 打包 → 上傳至 S3 `packages/{package_id}/images.zip` → 更新打包狀態（file_count、file_size、download_url）
3. **輪詢**（`action: "package_status"`）：以 `package_id` 查詢 S3 → 回傳打包狀態，completed 時附上新產生的 pre-signed URL（有效期 1 小時）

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
