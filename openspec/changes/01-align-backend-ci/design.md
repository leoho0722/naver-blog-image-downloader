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
- 兩個後端 CI 的形狀一致：唯讀的檢查與測試、只在 PR 上執行且唯一可寫入的格式修正、只建置不推送的映像建置。
- 新的 job 結構由 `infra/contract/workflows` 的測試看守，之後的修改不會悄悄放寬權限或開始推送映像。

**Non-Goals:**

- 不改擷取程式與打包程式本身（共用的 `src/data_models.py` 例外，見「ruff 在 py312 下的 UP042：三個 enum 改用 StrEnum」）。
- 不改 Infra CI、Web CI、Backend CD、Backend Go CD、共用部署 workflow 與 Deploy Test 的步驟。
- 不改版號規則與 Backend CI 的觸發路徑（下一個 change）。
- 不抽出共用的映像建置 composite action。
- 不解決「以 GITHUB_TOKEN 推送的修正 commit 不會再觸發 CI」這個既有限制。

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

Dockerfile 從版本等於 `required-version` 的 `ghcr.io/astral-sh/uv` 映像複製 `uv` 執行檔；先複製 `pyproject.toml` 與 `uv.lock`，以 `uv sync --frozen --no-dev --no-install-project --no-cache` 安裝正式依賴（不含 ruff）到固定路徑 `/opt/venv`（`UV_PROJECT_ENVIRONMENT`）的虛擬環境。建立虛擬環境時以 `UV_PYTHON=3.12` 指定基底映像的系統 Python，並設定 `UV_PYTHON_DOWNLOADS=never`，避免 uv 下載另一個 Python；`UV_COMPILE_BYTECODE=1` 在建置時先編譯 `.pyc`，和原本 pip 安裝的預設行為相同（Lambda 的檔案系統唯讀，執行時無法寫入）。把虛擬環境的 `bin` 放到 `PATH` 最前面，所以 `ENTRYPOINT [ "python", "-m", "awslambdaric" ]` 與 `CMD` 不必改。`PLAYWRIGHT_BROWSERS_PATH=/ms-playwright` 照舊，虛擬環境裡的 Playwright 1.65.3 使用基底映像已經裝好的瀏覽器。

`.dockerignore` 維持「先排除全部、再列出需要的檔案」的白名單，放行項目改成 `Dockerfile`、`pyproject.toml`、`uv.lock` 與 `src/`；`tests/test_dockerignore.py` 的 `ALLOWED_ENTRIES` 同步更新。

替代方案：以 `uv export` 匯出鎖定清單，再以 `uv pip install --system` 裝進系統 Python。不採用，因為多一個匯出步驟，而 `uv sync --frozen` 直接依 `uv.lock`（含雜湊）安裝，是 uv 文件記載的 Docker 用法。

### 以測試看守建置設定的一致性

新增 `apps/backend/tests/test_build_config.py`，以標準函式庫讀取 Dockerfile 與 `pyproject.toml`（`tomllib`）：

- Dockerfile 的 Playwright 基底映像標籤（`vX.Y.Z-<系統>`）中的版本必須等於 `pyproject.toml` 中 `playwright==X.Y.Z` 的版本。
- Dockerfile 的 `ghcr.io/astral-sh/uv:<版本>` 必須等於 `required-version` 鎖定的版本。
- `.python-version` 的版本必須等於 `requires-python` 的下限與 ruff 的 `target-version`。
- Dockerfile 的 `ENV UV_PYTHON` 必須等於 `.python-version`：它決定映像裡的虛擬環境用哪個 Python，只改 `.python-version` 而忘了它時，CI 與正式映像的 Python 次版本會不同。（實作時補入。）

找不到、重複或格式不對時一律失敗，不會因為「找不到」而默默通過。

### Lint 與格式修正拆成唯讀檢查與 PR 專用的修正 job

Backend CI：

- `lint`：只有 `contents: read`，checkout 設 `persist-credentials: false`；以 `astral-sh/setup-uv`（`working-directory: apps/backend`）安裝 uv 與 Python，`uv sync --locked --only-dev` 只裝 ruff；`ruff check .` 與 `ruff format --check .` 設 `continue-on-error`，以 job output 回報是否有問題；PR 以外的事件（push、手動執行的 `workflow_dispatch`）有問題就失敗。
- `lint-autofix`：`needs: lint`，只在 `pull_request` 且 `lint` 回報有問題時執行，是唯一 `contents: write` 的 job；checkout PR 分支（需要憑證才能推回）；`uv sync --locked --only-dev` 後執行 `ruff check . --fix --exit-zero` 與 `ruff format .`，有變更才 commit（訊息沿用「style: 自動修正程式碼風格 (Ruff)」）並推回；修正後再跑一次 `ruff check .` 與 `ruff format --check .`，仍有問題就讓這個 job 失敗。`--exit-zero` 讓修不掉的問題存在時，安全的修正仍會先推回，再由最後的檢查讓 job 失敗。

不再使用 `--unsafe-fixes`：不安全的修正可能改變程式語意，不應在沒有人審查的情況下自動推回；修不掉的問題會讓 PR 失敗，由人處理。修正 job 只安裝 ruff，版本與雜湊由 `uv.lock` 鎖定；ruff 在 GitHub 的 Linux x86_64 runner 上有預先編譯的 wheel，uv 直接安裝 wheel，不會執行套件的建置腳本。可寫入的修正 job 關閉 setup-uv 的快取（`enable-cache: false`），不還原快取內容。

「PR 以外就失敗」而不是「push 上失敗」：手動執行也沒有自動修正，只看 push 的話，手動執行時的問題會被悄悄放過。（實作時決定，兩個 CI 相同。）

`astral-sh/setup-uv` 沒有 `v10` 這種浮動的大版本 tag（2026-12-04 以 GitHub API 查詢只有 `v10.4.2` 等完整版號），所以寫完整版號 `astral-sh/setup-uv@v10.4.2`，repo 內已有 `actions/upload-pages-artifact@v5.0.0` 的先例。

Backend Go CI 比照：gofmt 檢查留在 `test` job，設 `continue-on-error` 並以 job output 回報，PR 以外的事件不符就失敗；新增 `format-autofix` job，只在 `pull_request` 且檢查不符時執行，是唯一 `contents: write` 的 job，以 `actions/setup-go`（`go-version-file: apps/backend-go/go.mod`，`cache: false`）安裝 Go 後執行 `gofmt -w .`，有變更才 commit（訊息「style: 自動修正程式碼風格 (gofmt)」）並推回，再以 `gofmt -l .` 確認沒有剩餘。workflow 層級的 `permissions` 維持 `contents: read`（`TestBackendGoCIWorkflowPermissions` 看守）。

### Backend CI 的測試改用 uv

`test` job 以 `astral-sh/setup-uv` 安裝 uv 與 `.python-version` 指定的 Python，`uv sync --locked` 安裝正式依賴與 dev 群組，再以 `PYTHONPATH=src` 執行 `uv run --no-sync python -m unittest discover -s tests`。`--locked` 在 `uv.lock` 與 `pyproject.toml` 不一致時直接失敗，所以忘記重新鎖定的 PR 會被擋下。

### 兩個 CI 都建置映像，但不推送

Backend CI 新增 `image` job、Backend Go CI 新增 `image` job：只有 `contents: read`，checkout 設 `persist-credentials: false`，不宣告 environment、不讀取 secret 或 variable、沒有 `id-token`；以和共用部署 workflow 相同的旗標建置：

- Python：`docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend/Dockerfile apps/backend`
- Go：`docker build --provenance=false --sbom=false --platform linux/amd64 -f apps/backend-go/Dockerfile apps/backend-go`

不執行 `docker push`、`docker login`、`docker save`。和 CD 相同的旗標由新的一致性測試看守。CD 另外帶的 `--no-cache` 不需要：CI 的 runner 每次都是全新的，本來就沒有建置快取。

### 版號

`apps/backend/pyproject.toml` 從 2.0.0 bump 到 2.0.1（patch）：映像的基底與依賴安裝方式改變，而且 Backend CI 的 push 會觸發 Backend CD，在目前「版號已發布就失敗」的規則下不 bump 會失敗。`apps/backend-go/VERSION` 不 bump：Go 映像內容沒有改變，Backend Go CD 會因 tag 已存在而略過，並在 notice 列出未部署的路徑。

## Implementation Contract

這個 change 只改變 CI、建置、依賴版本與文件，Web 與 API 的行為不變；Backend CD 部署的映像改用 v1.65.3-noble 基底、Python 3.12，依賴版本由 `uv.lock` 決定。

驗收條件：

- `git check-ignore -v apps/backend/uv.lock` 沒有輸出，`uv.lock` 隨這個 change 一起 commit。
- 在 `apps/backend` 執行 `uv lock --check` 成功；`uv sync --locked` 後以 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 全部通過，包含新的 `test_build_config.py`；`uv run --no-sync ruff check .` 與 `ruff format --check .` 在 `target-version = "py312"` 下沒有問題。
- 刻意把 Dockerfile 的 uv 版本改成和 `required-version` 不同時，`test_build_config.py` 失敗（新測試在修改前確實能抓到不一致）。
- 在本機以上面兩個 `docker build` 指令建置 Python 與 Go 映像都成功；以 `docker run --rm --entrypoint python <映像> -c "import app"`（工作目錄為 `/var/task`）能匯入 Python 的入口模組，映像內 `python --version` 為 3.12.x，`importlib.metadata.version('playwright')` 為 `1.65.3`。
- `cd infra/contract && go test ./...` 全部通過，包含新增的 workflow 測試；`actionlint` 對兩個 workflow 沒有錯誤。
- 新的 workflow 測試至少檢查：Backend CI 與 Backend Go CI 只有修正 job 有 `contents: write`，而且它的 `if` 限定 `pull_request`；檢查、測試與 `image` job 的 checkout 都設 `persist-credentials: false`；`image` job 的 `docker build` 帶 `--provenance=false`、`--sbom=false`、`--platform linux/amd64`，job 內沒有 `docker push`、`docker login`、secret、variable 或 `id-token`；Backend CI 的 `test` 與 `lint` 以 `--locked` 執行 `uv sync`。
- 驗收重點是 Playwright 1.55.0 → 1.65.3 與正式環境 Python 3.10 → 3.12：在測試環境以 Deploy Test 部署這個分支後，用至少三篇不同的真實文章（包含照片多的長文與較舊的文章）跑一般擷取，每篇找到的照片數量都和正式環境（仍是升級前的版本）一致，打包下載也成功（使用者手動驗收）。

失敗模式：`uv.lock` 過期時 `lint` 與 `test` 失敗；`uv.lock` 沒有納入版控時 `lint`、`test` 與 `image` 都失敗；Dockerfile 與 `pyproject.toml`、`.python-version` 的版本不一致時 `test` 失敗；Dockerfile 壞掉時 `image` 失敗；PR 上 ruff 修不掉的問題讓 `lint-autofix` 失敗；PR 以外的格式或 lint 問題讓 `lint`（Python）或 `test`（Go）失敗。

範圍邊界：只改 `.github/workflows/backend-ci.yml`、`.github/workflows/backend-go-ci.yml`、`apps/backend` 的建置與依賴檔（含 `.gitignore`）、`infra/contract/workflows` 的測試檔，以及提到 `requirements.txt`、pip 或這兩個 CI 的文件。擷取與打包的程式碼不在範圍內；唯一的例外是 `apps/backend/src/data_models.py` 的三個 enum 改為 `StrEnum`（見上方決策），輸出與目前正式環境相同。

## Risks / Trade-offs

- [Playwright 從 1.55.0 升到 1.65.3，Chromium 跟著更新，Naver 文章頁的載入行為可能改變，例如延遲載入圖片的 `data-lazy-src`、`img.se-image-resource.egjs-visible` 的出現時機，導致找到的照片變少] -> 測試環境驗收時用多篇真實文章比對正式環境的照片數量；不一致就不合併，先回到 v1.55.0 基底映像，另開 change 修正擷取程式。
- [正式環境的 Python 從 3.10 升到 3.12] -> CI 早就以 3.12 跑測試；程式與測試沒有使用 3.12 已移除的模組；`(str, Enum)` 在 3.12 的 f-string 輸出改變，已改用 `StrEnum` 保持和目前正式環境一致；映像建置與 `import app` 檢查確認依賴在 3.12 可以安裝與匯入。
- [`StrEnum` 是 Python 3.11 才有的] -> 只有整個 change 一起部署（基底映像同時升到 3.12）才成立；回復時要 revert 整個 PR，不能只把 Dockerfile 換回 v1.55.0-jammy，否則 3.10 匯入 `data_models` 時會失敗。
- [依賴版本改由 `uv.lock` 鎖定後，正式映像裡 `boto3`、`httpx`、`awslambdaric` 的版本可能和目前線上不同] -> 同一次測試環境驗收涵蓋；有問題就調整鎖定版本後重新產生 `uv.lock`。驗收失敗時，可以分別建置「只換基底映像」與「只換依賴鎖定」的映像比對，找出原因。
- [ruff 的 `target-version` 改為 `py312` 後，可能出現新的語法升級建議] -> 在 1.2 執行 ruff，只套用安全的修正；修不掉的問題在這個 change 內處理，不留給 CI。實際只出現 UP042，處理方式見上方決策。
- [建置時多了從 ghcr.io 拉取 uv 映像這個外部依賴] -> 以固定版本拉取，版本由 `test_build_config.py` 和 `required-version` 綁在一起；ghcr.io 暫時無法連線時建置失敗、不會產生不完整的映像。
- [Python 映像很大，CI 多了建置映像的時間] -> `image` job 和其他 job 並行，不拖慢 lint 與測試的回饋；先不做快取，需要時再評估。
- [修正 job 推回的 commit 不會再觸發 CI，PR 最新的 commit 可能沒有檢查結果] -> 既有限制，與 Web CI 相同；這次不處理，記在 Non-Goals。

## Migration Plan

1. 在分支上完成全部修改，本機通過上面的驗收指令。
2. 以 Deploy Test 部署這個分支到測試環境，由使用者以本機 Web 預覽，用多篇真實文章比對正式環境的照片數量，並驗收打包下載。
3. 合併到 main：Backend CI 通過後，Backend CD 以版號 2.0.1 建置新映像並部署正式環境；Backend Go CI 通過後，Backend Go CD 因 tag 已存在而略過。
4. 回復：若正式環境出問題，revert 這個 PR（Dockerfile、依賴與 `data_models.py` 一起還原）並把版號 bump 到 2.0.2，Backend CD 會以 revert 後的 Dockerfile（v1.55.0-jammy、pip 安裝）重新建置部署；或依 `infra/README.md` 的「回復與緊急程序」，以上一個映像 digest 更新 `prod-photo-resources`。

## Open Questions

（無）
