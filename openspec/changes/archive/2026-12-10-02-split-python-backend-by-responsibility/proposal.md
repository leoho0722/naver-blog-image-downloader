## Why

`apps/backend/src/routes/photos.py` 有 946 行（2026-12-09 以 `wc -l` 量測），一個檔案混了六種會因不同原因修改的程式：HTTP 入口與 action 分派、一般擷取、任務生命週期、打包流程、圖片下載與 ZIP 內檔名、AI 圖片主機的安全規則。儲存層也放了業務規則（AI 逾時收斂在 `JobStore`、快取能否使用在 `PackageStore`），三個 store 各開一個 S3 連線，存放位置分散在兩個檔案的字串裡，打包 log 因此被存到 `jobs/{package_id}/`。後續的 #64（打包規則統一）、#65 與 #66（拆出打包與任務服務）、#72（打包 log 改存到 `packages/`）都以職責分開的結構為前提；前置的 #60 已於 2026-12-09 完成，`01-cover-python-backend-flows` 補上的流程測試是這次搬移的安全網。這是 GitHub issue #61 的第二步。

## What Changes

依「後端與 CI/CD 對齊計畫」（2026-12-04 定案）的「Python 依『為什麼會改』拆分」搬移程式，外部行為與所有存放位置完全不變：

- `routes/photos.py` 只留 HTTP 入口，暫時保留 action 分派；它是唯一決定 HTTP 狀態碼與回應形狀的地方。
- 新增 `workers.py`：`@worker` 註冊表、背景事件分派與共用的非同步自呼叫；`app.py` 改由它分派背景 worker。
- 新增 `jobs/repository.py`、`jobs/service.py`：任務文件與擷取 log 的讀寫，以及任務規則（AI 逾時收斂、可否打包）。`jobs/service.py` 的 `create`、`get`、`complete`、`fail`、`get_packageable`、`save_extraction_log` 是任務服務內部 API 的雛形；`confirm_dispatch` 與 `claim` 留給 #66。
- 新增 `extraction/naver.py`：Playwright 擷取、去重與排序，以及擷取 worker。
- 新增 `packager/`（打包服務，#61 原文寫作 `packaging/`，為避開 PyPI 的同名套件改名）：`repository`、`service`、`selection`、`filenames`、`fetcher`、`archive`、`worker`。
- 新增 `storage/s3.py`（S3 讀寫唯一的出口，也是唯一匯入 `botocore` 的地方）與 `storage/keys.py`（所有存放位置唯一的定義），移除 `job_store/` 套件；新增架構看守測試，檢查 S3 出口、存放位置字串與模組之間的匯入方向。
- 共用任務案例從 `apps/backend/tests/fixtures/ai-photo-jobs.json` 原樣搬到 `contracts/job/cases.json`，Backend CI 與 Backend Go CI 都在它變動時執行，兩份觸發路徑的看守同步更新。
- 搬移前先讓流程測試使用不同於預設值的 bucket 名稱：目前測試沒有設定 `S3_BUCKET_NAME`，後端的預設值 `naver-blog-download-jobs` 又剛好是正式 bucket 的名稱，搬移 bucket 的讀取時若讀錯變數名或寫死預設值，「所有 S3 呼叫用同一個 bucket」的斷言照樣通過（`01-cover-python-backend-flows` 封存前 `/spectra-review` 找到的缺口）。改在 `apps/backend/tests/flow_wiring.py` 匯入後端之前設定測試用的名稱，`flow_fakes.py` 不改。
- 測試只改 `apps/backend/tests/flow_wiring.py` 的接線與 `test_ai_image_download.py` 純函式測試的匯入；替身（`flow_fakes.py`）與其他測試案例一字不改地通過，作為行為不變的證據。
- 更新 `apps/backend` 的 CLAUDE.md、README 與兩份翻譯、`apps/backend-go/README.md`、`apps/backend-go/submit.go` 與 `submit_test.go` 指向舊位置的註解、`infra/README.md`；後端版號 bump patch（`2.0.4` → `2.0.5`），Go 不升版。

## Impact

- Affected specs: none
- Affected code:
  - New:
    - apps/backend/src/workers.py
    - apps/backend/src/jobs/__init__.py
    - apps/backend/src/jobs/repository.py
    - apps/backend/src/jobs/service.py
    - apps/backend/src/extraction/__init__.py
    - apps/backend/src/extraction/naver.py
    - apps/backend/src/packager/__init__.py
    - apps/backend/src/packager/repository.py
    - apps/backend/src/packager/service.py
    - apps/backend/src/packager/selection.py
    - apps/backend/src/packager/filenames.py
    - apps/backend/src/packager/fetcher.py
    - apps/backend/src/packager/archive.py
    - apps/backend/src/packager/worker.py
    - apps/backend/src/storage/__init__.py
    - apps/backend/src/storage/s3.py
    - apps/backend/src/storage/keys.py
    - apps/backend/tests/test_architecture_boundaries.py
    - contracts/job/cases.json
    - contracts/job/README.md
  - Modified:
    - apps/backend/src/app.py
    - apps/backend/src/routes/photos.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/tests/test_ai_image_download.py
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - apps/backend-go/submit.go
    - apps/backend-go/submit_test.go
    - apps/backend-go/README.md
    - .github/workflows/backend-ci.yml
    - .github/workflows/backend-go-ci.yml
    - infra/contract/workflows/backend_ci_test.go
    - infra/contract/workflows/backend_go_ci_test.go
    - infra/README.md
  - Removed:
    - apps/backend/src/job_store/__init__.py
    - apps/backend/src/job_store/base.py
    - apps/backend/src/job_store/job.py
    - apps/backend/src/job_store/log.py
    - apps/backend/src/job_store/package.py
    - apps/backend/tests/fixtures/ai-photo-jobs.json
- Compatibility: no capability-level observable behavior changes。HTTP 回應、背景 worker 事件、Lambda 非同步呼叫的內容、S3 存放位置、文件格式與 S3 錯誤的處理方式都不變；Backend CI 與 Backend Go CI 的觸發路徑改成監聽 `contracts/job/**`。
