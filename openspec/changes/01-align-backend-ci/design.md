## Context

這是 CI/CD 對齊第一批三個 change 的第一個（之後依序是「統一版號規則」與「平台發版線」，三者都會改到後端的 workflow，所以依序進行）。目前兩個後端 CI 的現況：

- **Backend CI**（`.github/workflows/backend-ci.yml`）有 `lint`、`test`、`templates` 三個 job。`lint` 整個 job 是 `contents: write`，checkout 時保留憑證，再 `pip install ruff`（沒鎖版）；在 PR 上檢查失敗就以 `ruff check . --fix --unsafe-fixes` 與 `ruff format .` 修正並推回，在 push 上失敗。`test` 以 Python 3.12 執行 `pip install -r requirements.txt` 後跑 `unittest`。
- **Backend Go CI**（`.github/workflows/backend-go-ci.yml`）的 `test` job 先檢查 gofmt，不符就直接失敗，不會自動修正；另有 `aiparser-contract` job。
- 兩個 CI 都不建置映像。映像只在 Backend CD 的共用部署 workflow（`.github/workflows/deploy-backend-component.yml`）的 build job 與 Deploy Test 建置，Dockerfile 或依賴出錯要到合併後才發現。
- Python 的依賴寫在 `apps/backend/requirements.txt`，只有 `playwright==1.55.0` 鎖版，`boto3`、`awslambdaric`、`httpx` 每次建置都裝當下的最新版；`apps/backend/uv.lock` 被 `apps/backend/.gitignore`（Python 範本 `# UV` 區塊裡沒有註解掉的 `uv.lock` 規則）忽略、從未納入版控，本機那份停在 1.5.1 而且沒有任何依賴；`pyproject.toml` 宣告 `requires-python = ">=3.10"`、ruff 的 `target-version = "py310"`，CI 用 3.12。
- 基底映像是 `mcr.microsoft.com/playwright/python:v1.55.0-jammy`（Ubuntu 22.04），以 apt 安裝系統預設的 `python3`，也就是 3.10；Python 3.10 的官方支援已在 2026-10 結束。2026-12-04 查 MCR 時最新版本是 v1.65.3（PyPI 上的 `playwright` 同為 1.65.3），提供 `jammy`、`noble`（Ubuntu 24.04）與 `resolute`（Ubuntu 26.04）三種系統；不指定系統的 `v1.65.3` 標籤和 `v1.65.3-noble` 指向同一個 digest，而 noble 的建置紀錄刪除了 `/usr/lib/python3.12/EXTERNALLY-MANAGED`，可確認映像內是 Python 3.12。
- Web CI（`.github/workflows/web-ci.yml`）已經示範較安全的格式修正做法：檢查放在唯讀 job 並輸出結果，修正放在另一個只在 PR 執行、唯一可寫入的 job，而且安裝套件時不執行安裝腳本。

既有決策沿用、不推翻：`01-manage-all-environments-with-cloudformation` / 「一致性檢查的位置與 CI 分工」（Backend CI 的 push 只保留會影響正式部署的路徑、模板檢查 job 的位置）與 `01-manage-all-environments-with-cloudformation` / 「Backend CD 改用 CloudFormation 部署」（build job 以 `--provenance=false --sbom=false` 建置映像、套件安裝在 Docker 建置容器內執行）。

## Goals / Non-Goals

**Goals:**

- 基底映像升級到 v1.65.3-noble，正式環境與 CI 都用 Python 3.12。
- Python 的依賴、ruff、uv 與 Python 版本各只有一個來源，CI 與映像用同一份鎖定的依賴與同一個 Python 次版本。
- 兩個後端 CI 的形狀一致：唯讀的檢查與測試、只在本 repo 的 PR 上執行且唯一可寫入的格式修正、只建置不推送的映像建置，同一個 PR 只保留最新一次推送的 run；兩個 workflow 的修正 job 排隊執行，不會互相讓對方的推送被拒絕。
- 新的 job 結構由 `infra/contract/workflows` 的測試看守，之後的修改不會悄悄放寬權限或開始推送映像。

**Non-Goals:**

- 不改擷取程式與打包程式本身（共用的 `src/data_models.py` 例外，見「ruff 在 py312 下的 UP042：三個 enum 改用 StrEnum」）。
- 不改 Infra CI、Web CI、Backend CD、Backend Go CD、共用部署 workflow 與 Deploy Test 的步驟。
- 不改版號規則與 Backend CI 的觸發路徑（下一個 change）。
- 不抽出共用的映像建置 composite action。
- 不解決「以 GITHUB_TOKEN 推送的修正 commit 不會再觸發 CI」這個既有限制；改用 GitHub App 的安裝 token 推送由 change `02-push-autofix-with-app-token` 處理（見下方「修正推回的 commit 不會觸發 CI」）。
- 不修改分支保護的必要檢查，由使用者在 GitHub 的 repo 設定自行調整。
- 不 bump `apps/backend-go/VERSION`（見「版號」）。
- 不把 Web CI 的 `format-autofix` 加入修正 job 的排隊 group（見「兩個修正 job 共用排隊的 concurrency group」）。
- 不處理打包時 `/tmp` 空間不足的既有問題（6.1 驗收時發現，正式環境的舊映像也一樣），另開 change。

## Decisions

### 基底映像升級到 v1.65.3-noble

Dockerfile 的基底改為 `mcr.microsoft.com/playwright/python:v1.65.3-noble`，`pyproject.toml` 鎖定 `playwright==1.65.3`，Python 版本統一為 3.12。

理由：

- Python 3.10 的官方支援已在 2026-10 結束，jammy 的系統 Python 只剩 Ubuntu 的安全修補。
- noble 是 Playwright 不指定系統時的預設版本，Ubuntu 24.04 的支援期比 22.04 長。
- noble 的 Python 3.12 正好是 CI 現在用的版本，CI 不必改 Python 版本，只有正式環境從 3.10 升到 3.12。
- 這個 change 本來就要重建映像、重新鎖定依賴並在測試環境驗收，一起升級只需要一次部署與一次驗收。

替代方案：

- 維持 v1.55.0-jammy，只做 CI 對齊，之後另開 change 升級。不採用，因為 CI 的 Python 會先從 3.12 降到 3.10、之後再升回來，等於變動兩次，也要多一次部署與驗收。
- 改用 v1.65.3-resolute（Ubuntu 26.04）。不採用，因為太新，映像內的 Python 版本也還沒確認。

程式碼檢查：`apps/backend/src` 與 `apps/backend/tests` 沒有使用 Python 3.12 已移除的模組（`distutils`、`imp`、`asynchat`、`asyncore`、`smtpd`）。

### Python 的依賴與工具版本只留一個來源

- `apps/backend/pyproject.toml` 的 `[project].dependencies` 列出正式依賴：`playwright==1.65.3`（必須等於基底映像的版本）、`boto3`、`awslambdaric`、`httpx`；實際版本由 `uv.lock` 鎖定。
- `[dependency-groups]` 的 `dev` 群組只有 `ruff`，以 `==` 鎖定實作當下的版本。
- `[tool.uv]` 的 `required-version` 鎖定 uv 版本（以 `==` 寫實作當下使用的版本），`astral-sh/setup-uv` 會從這裡讀取，不在 workflow 裡另寫一份。
- 新增 `apps/backend/.python-version`，內容為 `3.12`；`requires-python` 改為 `>=3.12`，ruff 的 `target-version` 改為 `py312`。
- 重新產生 `apps/backend/uv.lock`，刪除 `apps/backend/requirements.txt`。
- `uv.lock` 納入版控：`apps/backend/.gitignore` 的 `uv.lock` 規則改為註解 `#uv.lock`，和同一檔案 `Pipfile.lock`、`poetry.lock` 的寫法一致。沒有這一步，CI 的 checkout 與 Docker 的 build context 都拿不到 `uv.lock`，`uv sync --locked` 與 Dockerfile 的 `COPY pyproject.toml uv.lock ./` 都會失敗。（2026-12-04 實作時發現 `uv.lock` 從未被追蹤，經使用者同意補入。）

替代方案：保留 `requirements.txt`，改由 `uv export` 產生並在 CI 比對是否同步。不採用，因為仍然是兩份檔案，而且使用者偏好 Python 工具一律以 uv 與 `pyproject.toml` 管理。

### ruff 在 py312 下的 UP042：三個 enum 改用 StrEnum

ruff 改以 `py312` 檢查後，對 `src/data_models.py` 的 `JobStatus`、`PhotoAction`、`PackageStatus` 回報 UP042（同時繼承 `str` 與 `Enum`，建議改繼承 `StrEnum`），這是 ruff 標為不安全的修正，所以手動改為 `class X(StrEnum)`。

理由（2026-12-04 以 Python 3.10.22 與 3.12.16 實測）：

- Python 3.12 下 `(str, Enum)` 的成員放進 f-string 會輸出 `JobStatus.COMPLETED`，而目前正式環境（3.10）輸出 `completed`；`src/routes/photos.py` 有一處 debug log 以 f-string 輸出 `JobStatus`。改用 `StrEnum` 後 f-string 輸出 `completed`，和目前正式環境一致。
- `json.dumps`（API 回應與 S3 的任務 JSON）、和字串比較、`PhotoAction(raw_action)` 與 `match` 的結果，兩種寫法都相同；程式沒有對這三個 enum 呼叫 `str()`。

替代方案：以 `# noqa: UP042` 保留 `(str, Enum)`。不採用，因為升到 3.12 後 debug log 的輸出會和目前正式環境不同，等於在 CI 已用 3.12 的情況下把差異留給正式環境。

### 映像以 uv.lock 安裝到使用系統 Python 的虛擬環境

Dockerfile 從版本等於 `required-version` 的 `ghcr.io/astral-sh/uv` 映像複製 `uv` 執行檔；先複製 `pyproject.toml` 與 `uv.lock`，以 `uv sync --frozen --no-dev --no-install-project --no-cache` 安裝正式依賴（不含 ruff）到固定路徑 `/opt/venv`（`UV_PROJECT_ENVIRONMENT`）的虛擬環境。建立虛擬環境時以 `UV_PYTHON=3.12` 指定基底映像的系統 Python，並設定 `UV_PYTHON_DOWNLOADS=never`，避免 uv 下載另一個 Python；`UV_COMPILE_BYTECODE=1` 在建置時先編譯 `.pyc`，和原本 pip 安裝的預設行為相同（Lambda 的檔案系統唯讀，執行時無法寫入）。把虛擬環境的 `bin` 放到 `PATH` 最前面，方便在映像裡直接執行 `python` 與工具；`ENTRYPOINT` 改為 `[ "/opt/venv/bin/python", "-m", "awslambdaric" ]`，以絕對路徑執行虛擬環境的 python：awslambdaric 只裝在虛擬環境，若函式的環境變數覆寫了 `PATH`，只寫 `python` 會改用沒有 awslambdaric 的系統 Python，每次冷啟動都失敗（PR #53 的 review 指出，2026-12-04 加入）。`CMD` 不變。`PLAYWRIGHT_BROWSERS_PATH=/ms-playwright` 照舊，虛擬環境裡的 Playwright 1.65.3 使用基底映像已經裝好的瀏覽器。

`.dockerignore` 維持「先排除全部、再列出需要的檔案」的白名單，放行項目改成 `Dockerfile`、`pyproject.toml`、`uv.lock` 與 `src/`；`tests/test_dockerignore.py` 的 `ALLOWED_ENTRIES` 同步更新。

替代方案：以 `uv export` 匯出鎖定清單，再以 `uv pip install --system` 裝進系統 Python。不採用，因為多一個匯出步驟，而 `uv sync --frozen` 直接依 `uv.lock`（含雜湊）安裝，是 uv 文件記載的 Docker 用法。

### 以測試看守建置設定的一致性

新增 `apps/backend/tests/test_build_config.py`，以標準函式庫讀取 Dockerfile 與 `pyproject.toml`（`tomllib`）：

- Dockerfile 的 Playwright 基底映像標籤（`vX.Y.Z-<系統>`）中的版本必須等於 `pyproject.toml` 中 `playwright==X.Y.Z` 的版本。
- Dockerfile 的 `ghcr.io/astral-sh/uv:<版本>` 必須等於 `required-version` 鎖定的版本。
- `.python-version` 的版本必須等於 `requires-python` 的下限與 ruff 的 `target-version`。
- Dockerfile 的 `ENV UV_PYTHON` 必須等於 `.python-version`：它決定映像裡的虛擬環境用哪個 Python，只改 `.python-version` 而忘了它時，CI 與正式映像的 Python 次版本會不同。（實作時補入。）
- Dockerfile 的 `ENTRYPOINT` 第一個元素必須等於 `ENV UV_PROJECT_ENVIRONMENT` 加上 `/bin/python`：改了虛擬環境的位置卻忘了入口點時，映像會找不到 python。（PR #53 review 後補入。）

找不到、重複或格式不對時一律失敗，不會因為「找不到」而默默通過。

### Lint 與格式修正拆成唯讀檢查與 PR 專用的修正 job

Backend CI：

- `lint`：只有 `contents: read`，checkout 設 `persist-credentials: false`，並以 `ref: ${{ github.event.pull_request.head.sha || github.sha }}` 取得 PR 分支最新的 commit（push 與手動執行時是觸發的 commit），也就是自動修正 job 會修改的版本；fork 的 PR 也適用，因為本 repo 會為每個 PR 保留 `refs/pull/<編號>/head`，不必以 `repository` 改從 fork 取得（fork 若是私人 repo，本 repo 的唯讀 token 可能讀不到）；以 `astral-sh/setup-uv`（`working-directory: apps/backend`）安裝 uv 與 Python，`uv sync --locked --only-dev` 只裝 ruff；`ruff check .` 與 `ruff format --check .` 設 `continue-on-error`，以 job output 回報是否有問題；不會自動修正的情況（PR 以外的事件，也就是 push 與手動執行的 `workflow_dispatch`，以及來自 fork 的 PR）有問題就失敗。
- `lint-autofix`：`needs: lint`，只在 `pull_request`、PR 來自本 repo（`github.event.pull_request.head.repo.full_name == github.repository`）且 `lint` 回報有問題時執行，是唯一 `contents: write` 的 job；checkout PR 分支（需要憑證才能推回）；`uv sync --locked --only-dev` 後執行 `ruff check . --fix --exit-zero` 與 `ruff format .`，接著在同一個 job 內再跑一次 `ruff check .` 與 `ruff format --check .`；兩者都通過才 commit（訊息沿用「style: 自動修正程式碼風格 (Ruff)」，沒有變更就不 commit）並推回，仍有問題就讓這個 job 失敗、不推回任何 commit，並提示在本機執行 `uv run ruff check --fix .` 與 `uv run ruff format .`。`--exit-zero` 讓修不掉的問題存在時，`ruff format .` 與後面的檢查照常執行，檢查會列出所有修不掉的問題。

先檢查、通過才推送（spectra-review 指出，2026-12-05 調整；Supersedes：本決策原本的「`--exit-zero` 讓修不掉的問題存在時，安全的修正仍會先推回，再由最後的檢查讓 job 失敗」）：以 GITHUB_TOKEN 推回的 commit 不會觸發 CI，先推回再失敗時，失敗結果掛在已經不是最新的 commit 上，PR 最新的 commit 沒有任何檢查，在 PR 頁面上不容易發現；`main` 目前沒有必要檢查，這樣的 PR 仍可合併，合併後 `main` 上的 `lint` 失敗，Backend CD 也不會部署。改成先檢查後，修不掉的問題讓失敗留在 PR 最新的 commit 上。代價是修不掉的問題存在時，能安全修正的部分也不會自動推回；這些問題本來就要人在本機處理，本機執行 `ruff check --fix` 會一併修好。

不再使用 `--unsafe-fixes`：不安全的修正可能改變程式語意，不應在沒有人審查的情況下自動推回；修不掉的問題會讓 PR 失敗，由人處理。不安全的修正也可以從 Ruff 的設定打開（`[tool.ruff]` 的 `unsafe-fixes = true`），Ruff 也會讀取另外放的 `ruff.toml` 或 `.ruff.toml`，Ruff 的 `--config` 也能直接寫入設定值（例如 `--config "unsafe-fixes = true"`）或指向任何位置的設定檔（2026-12-05 以 Ruff 0.17.6 實測，`unsafe_fixes` 由 `hint` 變成 `enabled`；Ruff 的環境變數沒有能打開不安全修正的），所以除了 workflow 測試看守 Backend CI 沒有任何步驟帶 `--unsafe-fixes` 或 `--config`（Ruff 設定一律寫在 `pyproject.toml`，不從指令列另外傳入；spectra-review 指出，2026-12-05 調整），`test_build_config.py` 也看守 `pyproject.toml` 沒有打開 `unsafe-fixes`、`apps/backend` 沒有另外的 Ruff 設定檔，`[tool.ruff]` 也不以 `extend` 引入其他設定檔（被引入的檔案同樣能打開 `unsafe-fixes`，Ruff 設定一律直接寫在 `apps/backend/pyproject.toml`）。找設定檔時只略過 Ruff 預設也會排除的資料夾名稱（以專案固定的 Ruff 0.17.6 實測的 `exclude` 預設值為準，共 25 項，例如 `.git`、`.venv`、`.ruff_cache`、`.pytest_cache`、`node_modules`、`dist`；官方文件列的預設值少了 `.ipynb_checkpoints`、`.pyenv`、`.pytest_cache`、`.vscode`、`site-packages` 五項，實際行為會略過它們，2026-12-05 實測）、`__pycache__` 與 `UV_PROJECT_ENVIRONMENT` 指向的虛擬環境，其他以 `.` 開頭的資料夾（例如 `.hidden`、`.scripts`、`.idea`）照樣檢查；升級 Ruff 時要重新確認這份清單：Ruff 會處理隱藏資料夾裡的程式並套用其中的設定檔（PR AI Review 與 spectra-review 指出，2026-12-05 調整）；`lint.extend-safe-fixes` 是逐條規則、經人審查的設定，不在禁止之列。修正 job 只安裝 ruff，版本與雜湊由 `uv.lock` 鎖定；ruff 在 GitHub 的 Linux x86_64 runner 上有預先編譯的 wheel，uv 直接安裝 wheel，不會執行套件的建置腳本。可寫入的修正 job 關閉 setup-uv 的快取（`enable-cache: false`），不還原快取內容；`format-autofix` 的 setup-go 同樣設 `cache: false`，兩者都由 workflow 測試看守。

「PR 以外就失敗」而不是「push 上失敗」：手動執行也沒有自動修正，只看 push 的話，手動執行時的問題會被悄悄放過。（實作時決定，兩個 CI 相同。）

`astral-sh/setup-uv` 以完整 commit SHA 固定：`astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951 # v10.4.2`，Backend CI 的三處（`lint`、`lint-autofix`、`test`）完全相同。`lint-autofix` 是唯一可寫入的 job，checkout 時刻意保留推送用的 token（存在 `.git/config`），之後才執行 setup-uv；第三方 action 的 tag 可以被移動或覆寫，上游被入侵時，這個步驟就讀得到 token、能推送到本 repo 的任何分支，SHA 則不會被移動。GitHub 官方的 `actions/*`（checkout、setup-go）維持版本 tag。（PR #53 的 PR AI Review 指出，2026-12-05 調整；Supersedes：本決策原本的「`astral-sh/setup-uv` 沒有 `v10` 這種浮動的大版本 tag，所以寫完整版號 `astral-sh/setup-uv@v10.4.2`」。v10.4.2 的 tag 在 2026-12-05 以 GitHub API 查詢指向 commit `36300bab3f61b84e19f32b6bd26b7897f3c7e951`。）

Backend Go CI 比照：gofmt 檢查放在獨立的唯讀 job `format`（checkout 寫法和 `lint` 相同、不保留憑證，以 `actions/setup-go` 的 `go-version-file: apps/backend-go/go.mod` 安裝 Go 並關閉快取），設 `continue-on-error` 並以 job output 回報，不會自動修正的情況不符就失敗；`test` job 只做 go vet 與測試。新增 `format-autofix` job，`needs: format`，只在 `pull_request`、PR 來自本 repo 且檢查不符時執行，是唯一 `contents: write` 的 job，以 `actions/setup-go`（`go-version-file: apps/backend-go/go.mod`，`cache: false`）安裝 Go 後執行 `gofmt -w .`，再以 `gofmt -l .` 確認沒有剩餘，通過才 commit（訊息「style: 自動修正程式碼風格 (gofmt)」，沒有變更就不 commit）並推回。Go 這邊也是先確認、通過才推回（PR AI Review 指出，2026-12-05 調整；Supersedes：本決策原本的「Go 這邊維持先推回、再確認的順序」）：gofmt 沒有「修不掉」的格式問題，語法錯誤時 `gofmt -w .` 也會在推送前停止，原本推送後才做的確認實質上一定通過、沒有保護作用；順序又和 Ruff 的修正 job 相反，容易被誤以為兩者等價。改成相同的順序後，確認步驟真正擋在推送前，workflow 測試也能以同一條規則看守兩個修正 job。workflow 層級的 `permissions` 維持 `contents: read`（`TestBackendGoCIWorkflowPermissions` 看守）；`test` job 也明確宣告 `contents: read`，和其他 job 的寫法一致（原本沿用 workflow 層級的設定，spectra-verify 建議，2026-12-05 調整）。

gofmt 檢查原本放在 `test` job 裡，`format-autofix` 依賴 `test`，go vet 或測試失敗時格式就不會自動修正，gofmt 問題只留下不會失敗的註記；拆成獨立 job 後，格式修正不必等測試通過。（PR #53 的 review 指出，2026-12-04 調整。）

### 來自 fork 的 PR 不自動修正，直接失敗

`pull_request` 事件在 fork 的 PR 上拿到的是唯讀 token，自動修正推不回 fork；而 `actions/checkout` 的 `ref: ${{ github.head_ref }}` 會在本 repo 找同名分支，fork 的 PR 會改到別的分支或 checkout 失敗。原本的寫法下，fork 的 PR 有格式問題時，檢查 job 不失敗（只在 PR 以外失敗），修正 job 修的是本 repo 的同名分支、沒有可推的變更也會成功，結果所有檢查都通過，問題要到合併後 push 到 main 才失敗，Backend CD 也不會執行。（PR #53 的 review 指出，2026-12-04 加入。）

所以：

- 自動修正 job 的 `if` 都加上 `github.event.pull_request.head.repo.full_name == github.repository`，只在來自本 repo 的 PR 上執行。
- 檢查 job 最後的失敗步驟改為「不會自動修正時就失敗」：`github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name != github.repository`，和檢查有問題一起成立時失敗。
- 檢查 job 的 checkout 改取 PR head 的 commit（見上一項決策），fork 的 PR 檢查的是 fork 的程式碼。

替代方案：改用 `pull_request_target` 讓 fork 的 PR 也能自動修正。不採用，因為那會讓 fork 的程式碼在有寫入權限的環境執行。

### 同一個 PR 只保留最新的 run

兩個後端 CI 在 workflow 層級加上：

```yaml
concurrency:
  group: ${{ github.event_name == 'pull_request' && format('{0}-pr-{1}', github.workflow, github.event.pull_request.number) || format('{0}-run-{1}', github.workflow, github.run_id) }}
  cancel-in-progress: true
```

PR 上有新的推送時，舊的 run 會被取消：PR 只需要最新 commit 的結果，也避免舊 run 的修正 job 推送時撞上新的 commit 而因非快轉被拒（PR #53 的 review 指出，2026-12-04 加入）。push 與手動執行以 `run_id` 各自放進獨立的 group，不會被取消，也不會互相取代：Backend CD 與 Backend Go CD 只接在「成功」的 CI 之後，main 上的 run 被取消會讓那個 commit 不部署。寫法比照 `backend-cd.yml` 把不合格的 run 以 `run_id` 分組的做法。

替代方案：只在修正 job 上設 job 層級的 concurrency，或推送前先 `git pull --rebase`。不採用，因為舊 run 的其他 job 仍會白跑，而且自動 rebase 可能把修正套到作者剛推上來、還沒檢查的 commit 上。

### 兩個修正 job 共用排隊的 concurrency group

6.3 驗收時實際發生：推一個 Python 與 Go 都格式不符的 commit 後，`format-autofix`（Backend Go CI）先推回修正，`lint-autofix`（Backend CI）在那之前已經 checkout 舊的 commit，推送因遠端已有新 commit 而被拒（fetch first），job 失敗；重新執行失敗的 job 才補上修正。兩個修正 job 分屬兩個 workflow，上一項的 workflow 層級 concurrency 管不到彼此，卻推到同一個 PR 分支。（2026-12-04 驗收發現。）

兩個修正 job 都加上 job 層級的 concurrency，group 名稱相同、不含 `github.workflow`：

```yaml
concurrency:
  group: autofix-pr-${{ github.event.pull_request.number }}
  cancel-in-progress: false
```

- concurrency group 在整個 repo 共用（不分 workflow），同一個 group 一次只有一個 job 執行；後到的 job 進入等待，等前一個結束才開始，所以它 checkout PR 分支時已經包含前一個推回的修正，推送不會被拒，也不必 rebase。
- `cancel-in-progress: false`：排隊時不取消執行中的修正 job，避免兩個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回（原本寫的「否則可能停在推送途中」不成立，見「測試的維護性調整」）。
- 同一個 group 預設最多只有一個等待中的 job（`queue: single`），更新的等待者會取代舊的；那只會發生在 PR 又有新的推送時，而舊 run 本來就會被上一項的 workflow 層級 concurrency 取消，不影響結果。
- 修正 job 只在 `pull_request` 上執行，group 一律有 PR 編號；group 名稱以 PR 編號區分，不同 PR 的修正 job 互不等待。

這和上一項決策中不採用的「只在修正 job 上設 job 層級的 concurrency」不同：那是拿來取代 workflow 層級的取消，這裡是在 workflow 層級的取消之外，另外讓兩個 workflow 的修正 job 排隊。

替代方案：推送被拒時先 `git pull --rebase` 再重試。不採用，理由和上一項相同：自動 rebase 可能把修正套到作者剛推上來、還沒檢查的 commit 上；只在「遠端的新 commit 全是另一個修正 job 推的」時才 rebase 可以避開，但 shell 邏輯多、不容易看守。

### Backend CI 的測試改用 uv

`test` job 以 `astral-sh/setup-uv` 安裝 uv 與 `.python-version` 指定的 Python，`uv sync --locked` 安裝正式依賴與 dev 群組，再以 `PYTHONPATH=src` 執行 `uv run --no-sync python -m unittest discover -s tests`。`--locked` 在 `uv.lock` 與 `pyproject.toml` 不一致時直接失敗，所以忘記重新鎖定的 PR 會被擋下。

### 兩個 CI 都建置映像，但不推送

Backend CI 新增 `image` job、Backend Go CI 新增 `image` job：只有 `contents: read`，checkout 設 `persist-credentials: false`，不宣告 environment、不讀取 secret 或 variable、沒有 `id-token`；以和共用部署 workflow 相同的旗標建置：

- Python：`docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend`
- Go：`docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend-go/Dockerfile apps/backend-go`

兩個 job 的顯示名稱分別是 `Build Python Image (no push)` 與 `Build Go Image (no push)`：GitHub 的必要檢查以顯示名稱辨識，名稱相同時之後無法分別設成必要檢查（spectra-review 指出，2026-12-05 調整）。

不執行 `docker push`、`docker login`、`docker save`。和 CD 相同的旗標由新的一致性測試看守。CD 另外帶的 `--no-cache` 不需要：CI 的 runner 每次都是全新的，本來就沒有建置快取。

### 映像以 digest 固定，並預先編譯應用程式

PR AI Review（LKAIKit）建議、使用者選擇在這個 change 處理（2026-12-05）：

- **基底映像與 uv 映像以 `tag@sha256:<digest>` 固定**：tag 可以被重新指向，正式映像的內容因此無法完全重現；這和可寫入 job 的 `setup-uv` 改以 commit SHA 固定是同一個理由，而這兩個映像會直接打包進正式 Lambda 映像。寫法保留可讀的版號、再鎖定內容：`mcr.microsoft.com/playwright/python:v1.65.3-noble@sha256:480ed4660a817474a498c4d4f8cd58871a6d4354e57aa048d8ed53c3f2cc17f6`、`ghcr.io/astral-sh/uv:0.13.10@sha256:a3ea1357342c1a4bf9a0c53a3deb1b55379aefa037338d8113d5771efa01774f`。兩者都是多架構 index 的 digest（2026-12-05 以 `docker buildx imagetools inspect` 查詢；Lambda 是 x86_64，由 index 選出 linux/amd64），內容和目前的 tag 相同。`test_build_config.py` 原本就從標籤取出版號比對，另外看守兩處都必須帶 64 碼的 `@sha256:` digest。repo 沒有 Dependabot 或 Renovate，升級時版號與 digest 要一起改，`apps/backend/CLAUDE.md` 寫明查詢方式。
- **`COPY src/` 之後預先編譯 `/var/task` 的程式**：`UV_COMPILE_BYTECODE=1` 只編譯虛擬環境裡的套件，應用程式碼沒有 `.pyc`；Lambda 的檔案系統唯讀，每次冷啟動都要在記憶體裡重新編譯，`__pycache__` 也寫不進去。改為在 `COPY src/` 之後以虛擬環境的 python 執行 `compileall`。編譯時帶 `--invalidation-mode unchecked-hash`（實作時決定）：`.pyc` 記錄原始檔的內容雜湊、載入時不再比對檔案修改時間，映像日後即使被重新打包、檔案時間被改寫，預先編譯的 `.pyc` 也不會被當成過期；代價是之後若有步驟在編譯後又改動 `/var/task` 的程式，舊 `.pyc` 不會失效，所以編譯步驟要維持在複製程式碼之後、映像內不再改動程式碼。這會改變正式映像的內容（多了應用程式的 `.pyc`），但程式行為不變；版號沿用這個 PR 已 bump、尚未發布的 2.0.1。不重做測試環境驗收：映像的其他內容不變，改以本機建置映像、在唯讀檔案系統下確認 `import app` 會載入預先編譯的 `.pyc`（5.7）。「基底映像的系統 Python 與虛擬環境各裝了一份 Playwright」牽涉依賴安裝方式的調整，不在這次範圍。

### 測試的維護性調整

同樣是 PR AI Review 的可選優化、使用者選擇處理（2026-12-05）：

- `test_build_config.py` 的 Ruff 預設排除清單是依 Ruff 0.17.6 實測手寫的，升級 Ruff 時沒有機制提醒重新確認。以常數記錄清單實測時的 Ruff 版本，和 `pyproject.toml` dev 群組 `ruff==` 的版本比對，不同就失敗並提示以 `ruff check --show-settings` 重新確認清單。
- `infra/contract/workflows/helpers_test.go` 的 `isUVProgram` 自己去掉路徑再比對名稱，和 `programName` 重複，改用 `programName`。
- 兩個修正 job 的 `cancel-in-progress: false` 註解原本寫「避免修正 job 停在推送途中」，不完全成立：workflow 層級的 `cancel-in-progress: true` 仍會在同一個 PR 有新推送時取消舊 run 裡的修正 job，而 `git push` 在遠端是原子更新，不會停在一半。改寫成「避免兩個 workflow 的修正 job 互相取消，導致其中一邊的修正沒有推回」。
- `helpers_test.go`（超過 2000 行）與 `test_build_config.py` 依主題拆檔，只搬移、不改任何函式內容與測試行為；拆檔前後的測試名稱清單必須相同。拆檔排在其他修改之後，避免同時改動同一個檔案。實際拆法（1.13、3.18 完成時記錄）：`test_build_config.py` 拆成 `tests/test_build_config_dockerfile.py`（Dockerfile 與映像）、`tests/test_build_config_versions.py`（Python 版本、依賴固定版本、uv.lock 專案版號）、`tests/test_build_config_ruff.py`（Ruff 設定看守），共用的路徑、讀檔與解析函式放在 `tests/build_config_support.py`，原檔刪除；這份 design 其他段落與已完成任務提到的 `test_build_config.py`，指的就是這組檔案。`helpers_test.go` 拆出 `permission_rules_test.go`、`checkout_uv_rules_test.go`、`autofix_rules_test.go`、`push_verification_rules_test.go`、`action_pinning_rules_test.go`、`image_build_rules_test.go`，共用的解析函式與 CD／部署用的輔助函式留在 `helpers_test.go`。Dockerfile、`pyproject.toml`、`apps/backend/CLAUDE.md` 與 `backend_ci_test.go` 註解裡的舊檔名同步改成新檔名。

### 修正推回的 commit 不會觸發 CI：這次只修正文件

PR AI Review 指出（2026-12-05）：`infra/README.md` 建議把兩個修正 job 列為必要檢查，但修正 job 以 `GITHUB_TOKEN` 推回的 commit 不會觸發任何 workflow（GitHub 官方文件：`GITHUB_TOKEN` 觸發的事件除了 `workflow_dispatch`、`repository_dispatch` 之外不會建立新的 workflow run）。問題不限於修正 job：只要設了任何必要檢查，自動修正成功後 PR 最新的 commit 上就沒有任何檢查結果，PR 會停在「等待檢查回報」，要有人再推一個 commit 才會重新執行 CI（6.6 驗收時 bot 推回 6832784 後就是這個狀態，直到下一次推送）。

使用者決定（2026-12-05）：

- **這個 change 只修正文件**：`infra/README.md` 的必要檢查段落與三份後端 README，寫明推回的 commit 不會觸發 CI、設了必要檢查時 PR 會停在等待，以及暫時的做法：在本機取得修正（`git pull`）後再推一個 commit，沒有其他改動時可推空的 commit（`git commit --allow-empty`）。修正 job 仍要列入必要檢查的理由不變（修不掉的問題只會讓修正 job 失敗）。
- **改用 GitHub App 的安裝 token 推送另開 change `02-push-autofix-with-app-token`**：官方文件指出改用 GitHub App 安裝 token 或個人 token 推送，推回的 commit 就會像一般推送一樣觸發 workflow，必要檢查能正常運作；個人 token 綁定個人帳號且會過期，所以選 GitHub App（只給 contents: write）。需要使用者先建立 App、安裝到 repo 並存兩個 secret，範圍和這個 change 不同，等使用者準備好再實作。
- **不採用的做法**：推回後以 `workflow_dispatch` 在新的 commit 上重跑 CI，要給修正 job 加上 `actions: write`，而且只補得到自己那個 workflow，Infra CI、PR AI Review 若列為必要檢查仍會卡住；只靠文件與推回後的提示，設了必要檢查後每次自動修正成功都要手動再推一次，自動修正失去意義，只適合當成過渡。
- 目前 `main` 沒有設分支保護，這個限制要等使用者設了必要檢查才會影響合併。

### 必要檢查與 paths 過濾：這次只修正建議

PR AI Review 在 998c4ae 指出（2026-12-05）：文件建議把兩個修正 job 列為必要檢查，但 Backend CI 與 Backend Go CI 都有 paths 過濾。GitHub 官方文件寫明：workflow 因 paths 過濾、分支過濾或 commit 訊息而沒有執行時，它的檢查會停在 Pending，要求這些檢查通過的 PR 無法合併；被 job 層級 `if` 略過的 job 才會當成成功。Web CI 與 Infra CI 也有 paths 過濾，所以把這些 CI 的任何 job 設成必要檢查，沒改到對應路徑的 PR（例如只改 Web 的 PR 對上 Backend CI 的檢查）都會一直卡住，不只是修正 job 的問題。

使用者決定（2026-12-05）：

- **這個 change 只修正建議**：`infra/README.md` 與三份後端 README 改為說明 paths 過濾的限制，目前不建議把這幾個 CI 的 job 設成必要檢查；之後改成不受 paths 過濾影響的設計時，兩個修正 job 也要計入（理由不變：來自本 repo 的 PR 上，修不掉的問題只會讓修正 job 失敗），而且修正 job 推回的 commit 不會觸發 CI（見上一節）。Supersedes 本 change 先前在文件寫的「設定分支保護的必要檢查時，兩個修正 job 也要列入」。
- **不受 paths 過濾影響的必要檢查另開 change**：做法例如拿掉 `pull_request` 的 paths 過濾，改由一個判斷變更範圍的 job 決定其他 job 要不要執行（略過的 job 算成功），或新增彙總結果的 workflow；四個 CI 要用同一種設計，Web CI 與 Infra CI 不在這個 change 的範圍，所以另開 change，先以 `/spectra-discuss` 比較做法。它和 `02-push-autofix-with-app-token` 各自有價值：沒有設必要檢查時，App token 也讓修正後的 commit 跑到測試。

### 版號

`apps/backend/pyproject.toml` 從 2.0.0 bump 到 2.0.1（patch）：映像的基底與依賴安裝方式改變，而且 Backend CI 的 push 會觸發 Backend CD，在目前「版號已發布就失敗」的規則下不 bump 會失敗。`apps/backend-go/VERSION` 不 bump：Go 映像內容沒有改變，Backend Go CD 會因 tag 已存在而略過，並在 notice 列出未部署的路徑。
`uv.lock` 記錄了專案本身的版號（專案那一筆 `[[package]]` 的 `version`），只改 `pyproject.toml` 的 `project.version` 會讓 `uv lock --check` 與 CI 的 `uv sync --locked` 失敗（2026-12-05 實測）。之後改後端版號一律在 `apps/backend` 以 `uv version --bump patch`（或 minor、major）執行，它會一併重新鎖定；手動改版號時要接著執行 `uv lock`。`test_build_config.py` 看守 `uv.lock` 裡專案本身的版號等於 `project.version`，本機跑測試就能看到清楚的錯誤訊息；`apps/backend/CLAUDE.md`、三份後端 README 的發版流程、`infra/README.md` 的發版檢查清單與緊急回復，以及根目錄 `CLAUDE.md` 的版號表同步寫明。（spectra-review 指出，2026-12-05 調整。）

## Implementation Contract

這個 change 只改變 CI、建置、依賴版本與文件，Web 與 API 的行為不變；Backend CD 部署的映像改用 v1.65.3-noble 基底、Python 3.12，依賴版本由 `uv.lock` 決定。

驗收條件：

- `git check-ignore -v apps/backend/uv.lock` 沒有輸出，`uv.lock` 隨這個 change 一起 commit。
- 在 `apps/backend` 執行 `uv lock --check` 成功；`uv sync --locked` 後以 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 全部通過，包含新的 `test_build_config.py`；`uv run --no-sync ruff check .` 與 `ruff format --check .` 在 `target-version = "py312"` 下沒有問題。
- 刻意把 Dockerfile 的 uv 版本改成和 `required-version` 不同時，`test_build_config.py` 失敗（新測試在修改前確實能抓到不一致）。
- 在本機以上面兩個 `docker build` 指令建置 Python 與 Go 映像都成功；以 `docker run --rm --entrypoint python <映像> -c "import app"`（工作目錄為 `/var/task`）能匯入 Python 的入口模組，映像內 `python --version` 為 3.12.x，`importlib.metadata.version('playwright')` 為 `1.65.3`；`docker inspect` 看到的 Entrypoint 是 `/opt/venv/bin/python -m awslambdaric`，以 `--entrypoint /opt/venv/bin/python` 能匯入 `awslambdaric` 與 `app`。
- `cd infra/contract && go test ./...` 全部通過，包含新增的 workflow 測試；`actionlint` 對兩個 workflow 沒有錯誤。
- 新的 workflow 測試至少檢查：Backend CI 與 Backend Go CI 只有修正 job 有 `contents: write`，而且它的 `if` 限定 `pull_request` 與來自本 repo 的 PR；兩個 workflow 的 concurrency 和上面的 group 與 `cancel-in-progress: true` 相同；`lint` 與 `format` 的 checkout 取 PR head 的 commit、不改 `repository`，失敗步驟在 PR 以外與 fork 的 PR 上生效；Backend Go CI 的 `format` 只有 `contents: read`、`format-autofix` 只依賴 `format`、`test` 不再執行 gofmt；檢查、測試與 `image` job 的 checkout 都設 `persist-credentials: false`；`image` job 的 `docker build` 帶 `--provenance=false`、`--sbom=false`、`--platform linux/amd64`，job 內沒有 `docker push`、`docker login`、secret、variable 或 `id-token`；Backend CI 的 `test` 與 `lint` 以 `--locked` 執行 `uv sync`；`lint-autofix` 與 `format-autofix` 都有 job 層級的 concurrency，group 都是 `autofix-pr-${{ github.event.pull_request.number }}`（兩個 workflow 完全相同）且 `cancel-in-progress: false`；`lint-autofix` 含 `git push` 的步驟排在執行 `ruff check .` 與 `ruff format --check .` 的步驟之後，這些檢查步驟與推送步驟都沒有 `continue-on-error` 與 `if` 條件（檢查步驟被條件略過時，推送一樣會執行）；Backend CI 沒有任何步驟帶 `--unsafe-fixes`，`run` 的指令與 `with` 的輸入都算；`lint-autofix` 的 setup-uv 設 `enable-cache: false`、`format-autofix` 的 setup-go 設 `cache: false`；兩個 workflow 裡有任何 write 權限的 job（不只 `contents: write`；workflow 層級有 write 時所有 job 都算）裡，`uses` 不是 GitHub 官方 `actions/` 或 repo 內 `./` 的 action，都以 40 碼的 commit SHA 固定；Backend CI 各 job 引用的 `astral-sh/setup-uv` 完全相同；`format-autofix` 含 `git push` 的步驟同樣排在執行 `gofmt -l` 的步驟之後，兩者都不能有 `continue-on-error` 與 `if`；檢查 job 的輸出和修正 job 的 `if` 接得上：Backend CI 的 `lint` 以 `outputs.issues_found` 回報 `lint_check`、`format_check` 兩個步驟（都設 `continue-on-error: true`）的結果，Backend Go CI 的 `format` 以 `outputs.format_failed` 回報 `gofmt_check`，兩個修正 job 的 `if` 以 `&&` 切開後各有一段剛好是 `needs.<檢查 job>.outputs.<名稱> == 'true'`；兩個修正 job 的確認步驟都有 `exit` 加上非 0 數字的指令（Ruff 的結束碼被 `|| status=1` 收下、`gofmt -l` 永遠回傳 0，擋下推送的是這個 `exit`）；判斷 `docker build` 時以程式名稱剛好是 `docker` 為準，`nvidia-docker` 之類名稱以 docker 結尾的程式不算。
- `test_build_config.py` 看守 `pyproject.toml` 的 `[tool.ruff]` 沒有把 `unsafe-fixes` 設為 true，`apps/backend` 沒有 `ruff.toml` 或 `.ruff.toml`（子資料夾也一樣），也沒有其他含 `[tool.ruff]` 的 `pyproject.toml`，`[tool.ruff]` 沒有設定 `extend`；找設定檔時只略過 Ruff 預設排除的資料夾、`__pycache__` 與 uv 的虛擬環境；`uv.lock` 裡專案本身的版號等於 `project.version`。
- 驗收重點是 Playwright 1.55.0 → 1.65.3 與正式環境 Python 3.10 → 3.12：在測試環境以 Deploy Test 部署這個分支後，用至少三篇不同的真實文章（包含照片多的長文與較舊的文章）跑一般擷取，每篇找到的照片數量都和正式環境（仍是升級前的版本）一致，打包下載也成功（使用者手動驗收）。
- 在 PR 上推一個 Python 與 Go 都故意格式不符的 commit：`lint-autofix` 與 `format-autofix` 第一次執行就都成功，各推回一個修正 commit，不必重新執行。
- 在 PR 上推一個同時有能安全修正（例如 import 順序）與修不掉（例如沒有使用的區域變數 F841，它的修正屬於不安全的修正）的 Python 問題的 commit：`lint-autofix` 失敗、沒有推回任何 commit，失敗結果在 PR 最新的 commit 上；再推一個只拿掉修不掉問題的 commit：`lint-autofix` 推回一個修正 commit 並成功。PR 的檢查清單出現 `Build Python Image (no push)` 與 `Build Go Image (no push)`。
- 在 PR 上推一個 Go 格式不符的 commit：`format-autofix` 確認沒有剩餘後推回一個修正 commit 並成功，修正後的程式碼與原本一致。

失敗模式：`uv.lock` 過期時 `lint` 與 `test` 失敗；`uv.lock` 沒有納入版控時 `lint`、`test` 與 `image` 都失敗；Dockerfile 與 `pyproject.toml`、`.python-version` 的版本不一致時 `test` 失敗；Dockerfile 壞掉時 `image` 失敗；PR 上 ruff 修不掉的問題讓 `lint-autofix` 失敗，而且不推回任何 commit；PR 以外與來自 fork 的 PR，格式或 lint 問題讓 `lint`（Python）或 `format`（Go）失敗；同一個 PR 有新的推送時，舊的 run 顯示為取消。

範圍邊界：只改 `.github/workflows/backend-ci.yml`、`.github/workflows/backend-go-ci.yml`、`apps/backend` 的建置與依賴檔（含 `.gitignore`）、`infra/contract/workflows` 的測試檔，以及提到 `requirements.txt`、pip、後端版號或這兩個 CI 的文件，PR AI Review 可選優化涉及的 Dockerfile（digest 與預先編譯）與測試檔拆檔，和因這個 change 而過時的文件（根目錄 `README.md` 的 Python 版本、`.github/workflows/deploy-test.yml` 的註解、`.archify` 的 GitHub Workflows 圖）。擷取與打包的程式碼不在範圍內；唯一的例外是 `apps/backend/src/data_models.py` 的三個 enum 改為 `StrEnum`（見上方決策），輸出與目前正式環境相同。

## Risks / Trade-offs

- [Playwright 從 1.55.0 升到 1.65.3，Chromium 跟著更新，Naver 文章頁的載入行為可能改變，例如延遲載入圖片的 `data-lazy-src`、`img.se-image-resource.egjs-visible` 的出現時機，導致找到的照片變少] -> 測試環境驗收時用多篇真實文章比對正式環境的照片數量；不一致就不合併，先回到 v1.55.0 基底映像，另開 change 修正擷取程式。
- [正式環境的 Python 從 3.10 升到 3.12] -> CI 早就以 3.12 跑測試；程式與測試沒有使用 3.12 已移除的模組；`(str, Enum)` 在 3.12 的 f-string 輸出改變，已改用 `StrEnum` 保持和目前正式環境一致；映像建置與 `import app` 檢查確認依賴在 3.12 可以安裝與匯入。
- [`StrEnum` 是 Python 3.11 才有的] -> 只有整個 change 一起部署（基底映像同時升到 3.12）才成立；回復時要 revert 整個 PR，不能只把 Dockerfile 換回 v1.55.0-jammy，否則 3.10 匯入 `data_models` 時會失敗。
- [依賴版本改由 `uv.lock` 鎖定後，正式映像裡 `boto3`、`httpx`、`awslambdaric` 的版本可能和目前線上不同] -> 同一次測試環境驗收涵蓋；有問題就調整鎖定版本後重新產生 `uv.lock`。驗收失敗時，可以分別建置「只換基底映像」與「只換依賴鎖定」的映像比對，找出原因。
- [ruff 的 `target-version` 改為 `py312` 後，可能出現新的語法升級建議] -> 在 1.2 執行 ruff，只套用安全的修正；修不掉的問題在這個 change 內處理，不留給 CI。實際只出現 UP042，處理方式見上方決策。
- [建置時多了從 ghcr.io 拉取 uv 映像這個外部依賴] -> 以固定版本拉取，版本由 `test_build_config.py` 和 `required-version` 綁在一起；ghcr.io 暫時無法連線時建置失敗、不會產生不完整的映像。
- [Python 映像很大，CI 多了建置映像的時間] -> `image` job 和其他 job 並行，不拖慢 lint 與測試的回饋；先不做快取，需要時再評估。push 到 `main` 時 `image` job 也會執行：Backend CD 要等整個 Backend CI 完成才開始，部署因此延後（`464fa9d` 的 run 實測：Backend CI 最慢的 job 由 38 秒變成映像的 58 秒，約多 20 秒；Backend Go CI 由 34 秒變成 72 秒，約多 40 秒），CI 建好的映像也不會被 CD 沿用，CD 會再建一次。延遲只有數十秒，保留「`main` 上映像建置失敗就不觸發 CD」的行為，維持在 push 時也建置（spectra-review 建議，使用者決定維持現狀）。
- [修正 job 推回的 commit 不會再觸發 CI，PR 最新的 commit 可能沒有檢查結果] -> 既有限制，與 Web CI 相同；這次不處理，記在 Non-Goals。Ruff 修不掉問題的情況已改為不推回，失敗留在最新的 commit；只有修正成功時，最新的 commit 才沒有檢查結果；設了必要檢查時，這會讓 PR 停在等待檢查回報，要再推一個 commit 才會重新執行 CI。文件寫明暫時的做法，根本的改進（改用 GitHub App 安裝 token 推送）由 change `02-push-autofix-with-app-token` 處理。
- [修不掉的問題存在時，能安全修正的部分也不會自動推回] -> 修不掉的問題本來就要人在本機處理；`lint-autofix` 失敗時提示在本機執行 `uv run ruff check --fix .` 與 `uv run ruff format .`，一併修好。
- [檢查 job 改名或拆分（Backend Go CI 的 `test` 改名、新增 `format`），分支保護若列了舊的 job 名稱會一直等待，若只列檢查 job，PR 上修不掉的問題只會讓修正 job 失敗] -> 目前 `main` 沒有設必要檢查；`infra/README.md` 寫明這幾個 CI 有 paths 過濾、目前不建議設成必要檢查，之後改成不受 paths 過濾影響的設計時再設，屆時要改列新的 job 名稱並計入修正 job（修正 job 沒有問題時顯示為略過，GitHub 把略過的 job 當成成功，不會擋合併）。
- [fork 的 PR 有格式問題時直接失敗，不會自動修正] -> 由提交者在本機修正；這比原本「全部通過、合併後才失敗」安全。
- [兩個修正 job 排隊後，後執行的那個要多等前一個跑完（實測 Go 的修正 job 約 10 秒，Ruff 約 12 秒）] -> 只在兩邊同時有格式問題時才會等待，影響很小。
- [以 SHA 固定後，repo 沒有 Dependabot，setup-uv 不會自動升級] -> 升級時手動查詢新版本 tag 指向的 commit，三處一起更新並改掉行尾的版本註解；workflow 測試確保三處一致。
- [Web CI 的 `format-autofix` 也會推回同一個 PR 分支，同一個 PR 同時改到 Web 與後端時仍可能撞車] -> Web CI 不在這次範圍；之後讓它的修正 job 使用同一個 group 名稱即可一起排隊。

## Migration Plan

1. 在分支上完成全部修改，本機通過上面的驗收指令。
2. 以 Deploy Test 部署這個分支到測試環境，由使用者以本機 Web 預覽，用多篇真實文章比對正式環境的照片數量，並驗收打包下載。
3. 合併到 main：Backend CI 通過後，Backend CD 以版號 2.0.1 建置新映像並部署正式環境；Backend Go CI 通過後，Backend Go CD 因 tag 已存在而略過。
4. 回復：若正式環境出問題，revert 這個 PR（Dockerfile、依賴與 `data_models.py` 一起還原）並把版號 bump 到 2.0.2，Backend CD 會以 revert 後的 Dockerfile（v1.55.0-jammy、pip 安裝）重新建置部署；或依 `infra/README.md` 的「回復與緊急程序」，以上一個映像 digest 更新 `prod-photo-resources`。

## Open Questions

（無）
