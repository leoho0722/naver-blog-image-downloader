## 1. Python 依賴與建置設定

- [x] 1.1 落實 design 的「基底映像升級到 v1.65.3-noble」：`apps/backend/Dockerfile` 的基底改為 `mcr.microsoft.com/playwright/python:v1.65.3-noble`，新增內容為 `3.12` 的 `apps/backend/.python-version`，`apps/backend/pyproject.toml` 的 `requires-python` 改為 `>=3.12`、ruff 的 `target-version` 改為 `py312`；verification：agent 內容審查，四處的版本一致。
- [x] 1.2 [after: 1.1] 落實 design 的「Python 的依賴與工具版本只留一個來源」與「版號」兩項決策，`apps/backend/pyproject.toml` 成為 Python 依賴的唯一來源並重新鎖定：`[project].dependencies` 列出 `playwright==1.65.3`、`boto3`、`awslambdaric`、`httpx`，`[dependency-groups]` 的 `dev` 只有以 `==` 鎖定的 `ruff`，`[tool.uv]` 的 `required-version` 以 `==` 鎖定 uv 版本，`[project].version` 改為 `2.0.1`；以 `uv lock` 重新產生 `apps/backend/uv.lock` 並刪除 `apps/backend/requirements.txt`；ruff 在 `py312` 下若有新的問題，只套用安全的修正，其餘手動處理；verification：在 `apps/backend` 執行 `uv lock --check` 成功，`uv sync --locked` 後 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 全部通過，`uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 沒有問題。
- [x] 1.3 [after: 1.2] Python 映像改從 `uv.lock` 安裝正式依賴：`apps/backend/Dockerfile` 從版本等於 `required-version` 的 `ghcr.io/astral-sh/uv` 映像複製 `uv`，以 `uv sync --frozen --no-dev --no-install-project` 安裝到使用系統 Python 的固定路徑虛擬環境（設定 `UV_PYTHON_DOWNLOADS=never`），虛擬環境的 `bin` 放在 `PATH` 最前面，`ENTRYPOINT` 與 `CMD` 不變；`apps/backend/.dockerignore` 的白名單改為 `Dockerfile`、`pyproject.toml`、`uv.lock`、`src/`，`apps/backend/tests/test_dockerignore.py` 的 `ALLOWED_ENTRIES` 同步；verification：`docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend` 成功，`docker run --rm --entrypoint python <映像> -c "import app"` 成功，映像內 `python --version` 為 3.12.x、`importlib.metadata.version('playwright')` 為 `1.65.3`，單元測試全部通過。
- [x] 1.4 [after: 1.3] 新增 `apps/backend/tests/test_build_config.py` 看守建置設定的一致性：Dockerfile 的 Playwright 基底映像標籤（`vX.Y.Z-<系統>`）中的版本等於 `pyproject.toml` 鎖定的 Playwright 版本、Dockerfile 的 uv 映像版本等於 `required-version`、`.python-version` 等於 `requires-python` 的下限與 ruff 的 `target-version`；verification：單元測試通過，且暫時把 Dockerfile 的 uv 版本改成不同值時這個測試失敗（新測試在修改前確實能抓到不一致），改回後通過。
- [x] 1.5 [after: 1.2] `apps/backend/uv.lock` 納入版控，讓 CI 的 checkout 與 Docker 的 build context 都拿得到它：`apps/backend/.gitignore` 的 `uv.lock` 忽略規則改為註解 `#uv.lock`（和同檔 `Pipfile.lock`、`poetry.lock` 的寫法一致），落實 design「Python 的依賴與工具版本只留一個來源」的最後一點；verification：`git check-ignore -v apps/backend/uv.lock` 沒有輸出，`git status --short apps/backend/uv.lock` 列出這個檔案。

## 2. Backend CI

- [x] 2.1 [after: 1.2] `.github/workflows/backend-ci.yml` 的 lint 拆成兩段式、測試改用 uv：`lint` 只有 `contents: read`、checkout 設 `persist-credentials: false`，以 `astral-sh/setup-uv`（`working-directory: apps/backend`）執行 `uv sync --locked --only-dev` 後跑 `ruff check .` 與 `ruff format --check .`，以 job output 回報結果、`push` 上有問題就失敗；新增 `lint-autofix`（`needs: lint`，只在 `pull_request` 且有問題時執行，唯一 `contents: write` 的 job），執行 `ruff check . --fix`（不帶 `--unsafe-fixes`）與 `ruff format .`、有變更才 commit 並推回，再檢查一次、仍有問題就失敗；`test` 以 `uv sync --locked` 安裝並以 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 執行；verification：agent 內容審查，`actionlint .github/workflows/backend-ci.yml` 沒有錯誤。
- [x] 2.2 [after: 1.3, 2.1] Backend CI 新增 `image` job，只建置 Python 映像、不推送：只有 `contents: read`、checkout 設 `persist-credentials: false`、沒有 environment、secret、variable 與 `id-token`，執行 `docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend`，沒有 `docker push`、`docker login`、`docker save`；verification：agent 內容審查，`actionlint .github/workflows/backend-ci.yml` 沒有錯誤。
- [x] 2.3 [after: 2.2] `infra/contract/workflows/backend_ci_test.go` 看守 Backend CI 的新結構，可共用的檢查寫成 `infra/contract/workflows/helpers_test.go` 的輔助函式：只有 `lint-autofix` 有 `contents: write` 且 `if` 限定 `pull_request`；`lint`、`test`、`image` 的 checkout 都設 `persist-credentials: false`；`lint` 與 `test` 以 `--locked` 執行 `uv sync`；`image` 的 `docker build` 帶 `--provenance=false`、`--sbom=false`、`--platform linux/amd64`，job 內沒有 `docker push`、`docker login`、secret、variable 或 `id-token`；verification：`cd infra/contract && go test ./workflows/` 通過，且暫時拿掉 `image` job 的 `--sbom=false` 時對應測試失敗，改回後通過。

## 3. Backend Go CI

- [x] 3.1 `.github/workflows/backend-go-ci.yml` 的 gofmt 改成兩段式：`test` job 的 gofmt 檢查設 `continue-on-error` 並以 job output 回報，`push` 上不符就失敗；新增 `format-autofix`（只在 `pull_request` 且檢查不符時執行，唯一 `contents: write` 的 job），以 `actions/setup-go`（`go-version-file: apps/backend-go/go.mod`）安裝 Go 後執行 `gofmt -w .`、有變更才 commit 並推回，再以 `gofmt -l .` 確認沒有剩餘；workflow 層級的 `permissions` 維持 `contents: read`；verification：agent 內容審查，`actionlint .github/workflows/backend-go-ci.yml` 沒有錯誤。
- [x] 3.2 [after: 3.1] Backend Go CI 新增 `image` job，只建置 Go 映像、不推送：權限與限制和 2.2 相同，執行 `docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend-go/Dockerfile apps/backend-go`；verification：agent 內容審查，`actionlint .github/workflows/backend-go-ci.yml` 沒有錯誤。
- [x] 3.3 [after: 2.3, 3.2] `infra/contract/workflows/backend_go_ci_test.go` 看守 Backend Go CI 的新結構，沿用 2.3 的輔助函式：只有 `format-autofix` 有 `contents: write` 且 `if` 限定 `pull_request`；`test`、`aiparser-contract`、`image` 的 checkout 都設 `persist-credentials: false`；`image` 的建置旗標與禁止事項和 2.3 相同；既有的 `TestBackendGoCIWorkflowPermissions` 與 `TestBackendGoCIAIParserContractJob` 照常通過；verification：`cd infra/contract && go test ./workflows/` 通過，且暫時拿掉 Go `image` job 的 `persist-credentials: false` 時對應測試失敗，改回後通過。

## 4. 文件

- [x] 4.1 [after: 1.3, 2.2, 3.2] 文件描述和新的依賴管理、基底映像與 CI 結構一致：`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md` 的目錄結構不再列出 `requirements.txt`、Backend CI 的 job 說明改成 `lint`、`lint-autofix`、`test`、`templates`、`image`，提到基底映像或 Python 版本之處改為 v1.65.3-noble 與 3.12；`apps/backend/CLAUDE.md` 的開發慣例補上以 uv 安裝依賴、執行測試與 ruff 的指令；`infra/README.md` 的 `.dockerignore` 說明改為放行 `pyproject.toml` 與 `uv.lock`，CI 一覽表補上兩個 CI 的 `image` 與格式修正 job；verification：agent 內容審查，且 `git grep -n -e "requirements.txt" -e "v1.55.0" -- apps/backend infra/README.md` 不再有指向舊安裝方式或舊基底映像的說明（`openspec/` 裡既有 spec 的追溯清單不在範圍內）。

## 5. 整體驗證

- [x] 5.1 [after: 1.4, 1.5, 2.3, 3.3, 4.1] 本機完整檢查通過：在 `apps/backend` 執行 `uv lock --check`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .` 與單元測試；在 `apps/backend-go` 執行 `gofmt -l .` 沒有輸出；`actionlint` 對兩個 workflow 沒有錯誤；`cd infra/contract && go test -race ./...` 通過；Python 與 Go 兩個映像以 2.2、3.2 的指令建置成功；verification：上述指令的實際輸出。

## 6. 使用者驗收

- [ ] 6.1 [after: 5.1] 使用者以 Deploy Test 把這個分支部署到測試環境，再以本機 Web 預覽，用至少三篇不同的真實文章（包含照片多的長文與較舊的文章）跑一般擷取，並對同樣的文章在正式網站（仍是升級前的 Playwright 1.55.0 與 Python 3.10）各跑一次；verification：每篇在測試環境找到的照片數量都和正式網站一致，且打包下載成功。
- [ ] 6.2 [after: 5.1] 使用者在 PR 的檢查結果確認新結構：Backend CI 的 `lint`、`test`、`templates`、`image` 通過、`lint-autofix` 因沒有問題而略過；Backend Go CI 的 `test`、`aiparser-contract`、`image` 通過、`format-autofix` 略過；verification：PR 的 Checks 頁面。
- [ ] 6.3 [after: 6.2] 使用者在這個 change 的 PR 上推一個 Python 與 Go 都故意格式不符的 commit：`lint-autofix` 與 `format-autofix` 各推回一個修正 commit，且修正 job 本身成功；修正後的程式碼與原本一致，不必另外移除。以 GITHUB_TOKEN 推回的 commit 不會再觸發 CI，驗收後再推一個 commit 讓最新的 commit 有檢查結果；verification：PR 上出現兩個由 github-actions 推回的修正 commit。

### 實作中的更新（2026-12-04）

- 實作時發現 `apps/backend/uv.lock` 被 `apps/backend/.gitignore` 忽略、從未納入版控；不處理的話 CI 的 `lint`、`test`、`image` 與 Backend CD 的映像建置都拿不到它。使用者決定把該規則改為註解並納入版控，新增 1.5 記錄這項修改，5.1 也改為在 1.5 之後。已完成的 1.2 描述不變。
- 1.2 的「其餘手動處理」：ruff 在 py312 下只回報 UP042，`JobStatus`、`PhotoAction`、`PackageStatus` 改為繼承 `StrEnum`（修改 `apps/backend/src/data_models.py`），理由見 design「ruff 在 py312 下的 UP042：三個 enum 改用 StrEnum」。
- 1.4 另外檢查 Dockerfile 的 `ENV UV_PYTHON` 等於 `.python-version`；2.1、3.1 的「push 上有問題就失敗」實作為「PR 以外（push 與手動執行）都失敗」，理由見 design「Lint 與格式修正拆成唯讀檢查與 PR 專用的修正 job」。
- 沒有取消任何任務，已完成的任務不變。
