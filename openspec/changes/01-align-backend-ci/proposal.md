## Why

兩個後端的 CI 嚴謹程度不一致：Python 的依賴大多沒有鎖版（`requirements.txt` 只鎖了 Playwright；`uv.lock` 被 `apps/backend/.gitignore` 忽略、從未納入版控，本機留著的那份停在 1.5.1 而且沒有任何依賴），CI 用 Python 3.12、映像卻用基底映像自帶的 3.10；Python lint job 整個 job 都有寫入權限，checkout 時保留憑證，再 `pip install ruff`（沒鎖版），安裝過程中執行的第三方程式拿得到可寫入 repo 的 token；兩個後端的 CI 都不建置映像，Dockerfile 或依賴出錯要到合併後 Backend CD 才發現。另外，基底映像 `mcr.microsoft.com/playwright/python:v1.55.0-jammy` 已落後最新的 v1.65.3，裡面的 Python 3.10 官方支援也已在 2026-10 結束。這是 CI/CD 對齊第一批三個 change 的第一個，後面的「統一版號規則」與「平台發版線」都會改到同樣的 workflow，所以先把兩個後端 CI 的形狀拉齊；既然這次本來就要重建映像、重新鎖定依賴並在測試環境驗收，基底映像也一併升級。

## What Changes

- 基底映像升級為 `mcr.microsoft.com/playwright/python:v1.65.3-noble`（Ubuntu 24.04、Python 3.12），Playwright 從 1.55.0 升到 1.65.3；正式環境的 Python 從 3.10 升到 3.12，和 CI 現在用的版本一致。
- Python 依賴與工具版本只留一個來源：依賴寫進 `apps/backend/pyproject.toml` 的 `[project].dependencies`（`playwright==1.65.3`），ruff 列為 `dev` 依賴群組並鎖版，uv 版本寫在 `[tool.uv]` 的 `required-version`，Python 版本寫在新的 `apps/backend/.python-version`（`3.12`），`requires-python` 與 ruff 的 `target-version` 同步改為 3.12；重新產生 `apps/backend/uv.lock` 並納入版控（`apps/backend/.gitignore` 的 `uv.lock` 忽略規則改為註解），刪除 `apps/backend/requirements.txt`。
- ruff 改以 `py312` 檢查後回報的 UP042，以手動把 `JobStatus`、`PhotoAction`、`PackageStatus` 三個 enum 改為繼承 `StrEnum` 處理：Python 3.12 下 `(str, Enum)` 放進 f-string 會印出 `JobStatus.COMPLETED`，改用 `StrEnum` 才和目前正式環境（3.10）印出的 `completed` 一致；寫進 JSON 與和字串比較的結果不變。
- Python 映像改從 `uv.lock` 安裝依賴：Dockerfile 從固定版本的 uv 映像複製 uv，以 `uv.lock` 把正式依賴安裝到使用基底映像系統 Python 的虛擬環境，不再用 pip；Lambda 入口點以虛擬環境 python 的絕對路徑執行，不依賴 `PATH`；`.dockerignore` 的白名單改為放行 `pyproject.toml` 與 `uv.lock`。
- 新增建置設定的一致性測試：Dockerfile 的 Playwright 基底映像版本必須等於 `pyproject.toml` 鎖定的 Playwright 版本，Dockerfile 的 uv 映像版本必須等於 `required-version`，`.python-version` 必須等於 `requires-python`、ruff 的 `target-version` 與 Dockerfile 的 `UV_PYTHON`，Dockerfile 的 `ENTRYPOINT` 必須以 `UV_PROJECT_ENVIRONMENT` 裡的 python 執行。
- Backend CI 的 lint 拆成兩個 job：唯讀的檢查 job（不保留憑證）與只在 PR 上、格式或 lint 不符時才執行的自動修正 job（唯一可寫入）；自動修正只套用安全的修正，修完先在同一個 job 內再檢查一次，通過才推回；仍有問題就不推回任何 commit、讓 PR 最新的 commit 顯示失敗（以 GITHUB_TOKEN 推回的 commit 不會觸發 CI，先推回再失敗會讓失敗結果掛在舊的 commit 上）；不安全的修正也不能從 Ruff 的設定檔打開；自動修正只在來自本 repo 的 PR 上執行，PR 以外（push 到 main、手動執行）與來自 fork 的 PR 有問題就直接讓檢查 job 失敗；檢查 job 檢查的是 PR 分支最新的 commit（fork 的 PR 從 fork 取得）。
- Backend CI 的測試改用 uv：以 `uv sync --locked` 安裝鎖定的依賴，Python 版本取自 `.python-version`。
- Backend CI 三處 `astral-sh/setup-uv` 改以完整 commit SHA 固定（`36300bab3f61b84e19f32b6bd26b7897f3c7e951`，即 v10.4.2）：`lint-autofix` 可寫入、checkout 時保留了推送用的 token，第三方 action 的 tag 可以被移動，上游被入侵時能讀到 token；SHA 不會被移動。
- Backend Go CI 的 gofmt 比照同樣的兩段式：檢查拆成獨立的唯讀 job（`format`）並輸出結果，PR 上由另一個 job 執行 `gofmt -w`、確認沒有剩餘後才推回（順序和 Ruff 的修正 job 相同），不必等 vet 與測試通過；原本的 `test` job 只做 go vet 與測試，並明確宣告唯讀權限；PR 以外與來自 fork 的 PR 直接失敗。
- 兩個後端的 CI 加上 workflow 層級的 concurrency：同一個 PR 有新的推送時取消還在執行的舊 run；push 到 main 與手動執行的 run 各自獨立，不會被取消或取代（Backend CD 只接在成功的 Backend CI 之後）。
- 兩個修正 job（`lint-autofix` 與 `format-autofix`）分屬兩個 workflow、卻推到同一個 PR 分支，同一個 commit 的 Python 與 Go 都有格式問題時，後推的那個會被拒絕（6.3 驗收時實際發生）；兩個修正 job 改為共用同一個以 PR 編號命名的 job 層級 concurrency group 排隊執行，後執行的那個等前一個推完才 checkout，不必 rebase。
- 兩個後端的 CI 都新增建置映像的 job：以和 Backend CD 相同的旗標（關閉 provenance 與 SBOM、指定 linux/amd64）建置，只建置、不推送，沒有任何 AWS 權限；兩個 job 的顯示名稱不同（`Build Python Image (no push)`、`Build Go Image (no push)`），之後要設成分支保護的必要檢查時才分得開。
- `infra/contract/workflows` 補上新 job 的一致性測試：權限、checkout 憑證、只在本 repo 的 PR 執行的條件、檢查 job 的 checkout 與失敗條件、Go 的 `format` job、concurrency、建置旗標與不推送、Ruff 修正 job 檢查通過才推送、不帶 `--unsafe-fixes`、可寫入的修正 job 關閉快取、可寫入 job 裡非 GitHub 官方的 action 以 SHA 固定；`apps/backend/tests/test_build_config.py` 另外看守 Ruff 設定沒有打開不安全的修正。
- 更新提到 `requirements.txt`、pip 或這兩個 CI 的文件：`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/CLAUDE.md`、`infra/README.md`。
- 後端改版號要一併更新 `uv.lock`：`uv.lock` 記錄了專案本身的版號，只改 `pyproject.toml` 的版號會讓 CI 的 `uv sync --locked` 失敗（已實測）；文件改寫成以 `uv version --bump patch` 改版號（或改完執行 `uv lock`），`test_build_config.py` 也看守兩邊的版號相同，本機就能看到清楚的錯誤訊息。
- 文件補上分支保護的必要檢查說明：本 repo 的 PR 上修不掉的問題只會讓修正 job 失敗、檢查 job 維持通過，設定必要檢查時兩個修正 job 也要列入（「設定必要檢查時要列入」這個建議已由下一條取代：因為 paths 過濾，目前不建議設必要檢查）。
- 同步更新因這個 change 而過時的文件：根目錄 `README.md` 技術棧的 Python 版本、`.github/workflows/deploy-test.yml` 提到 pip 的註解、`.archify` 的 GitHub Workflows 圖（Backend CI 與 Backend Go CI 的節點與說明卡）。
- 依 PR AI Review（LKAIKit）的可選優化，使用者選擇一併處理：Dockerfile 的基底映像與 uv 映像改以 `tag@sha256:<digest>` 固定，`test_build_config.py` 看守兩處都帶 digest；`COPY src/` 之後以虛擬環境的 python 預先編譯 `/var/task` 的程式，縮短冷啟動；Ruff 預設排除資料夾的清單綁定實測時的 Ruff 版本，升級 Ruff 就提醒重新確認；兩個修正 job 的 `cancel-in-progress: false` 註解改寫得更精確；英文 README 補上英文的章節說明；`isUVProgram` 改用 `programName`；`infra/contract/workflows/helpers_test.go` 與 `apps/backend/tests/test_build_config.py` 依主題拆檔（只搬移，不改行為）。
- 修正分支保護必要檢查的建議：Backend CI、Backend Go CI、Web CI、Infra CI 都有 paths 過濾，整個 workflow 沒觸發時它的檢查會一直停在 Pending、PR 無法合併，所以文件改為目前不建議把這些 CI 的 job 設成必要檢查，之後改成不受 paths 過濾影響的設計時，兩個修正 job 也要計入。
- 修正分支保護必要檢查的說明：兩個修正 job 以 `GITHUB_TOKEN` 推回的 commit 不會觸發任何 workflow，設了必要檢查時，自動修正成功後 PR 會停在等待檢查回報；`infra/README.md` 與三份後端 README 補上這個限制與暫時的做法（在本機取得修正後再推一個 commit）。
- `apps/backend/pyproject.toml` 版號從 2.0.0 bump 到 2.0.1（patch）：映像的基底與安裝方式改變，而且 Backend CI 的 push 會接著觸發 Backend CD，沒有 bump 會失敗。

## Non-Goals (optional)

- 不改擷取程式與打包程式本身：Playwright 升級後若頁面行為改變導致擷取失敗，先回到 v1.55.0 基底映像，另開 change 修正擷取程式。唯一的例外是共用的 `apps/backend/src/data_models.py`：三個 enum 改為 `StrEnum`，只為了消除 ruff 在 py312 下的問題，輸出與目前正式環境相同。
- 不採用 `v1.65.3-resolute`（Ubuntu 26.04）：太新，映像內的 Python 版本也還沒確認。
- 不改 Infra CI：`infra/contract` 的 gofmt 自動修正、cfn-lint 版號只留一處，留給 CI/CD 對齊第二批。
- 不改版號規則（Backend CD 的「失敗」改「略過」）與 Backend CI 的觸發路徑：屬於下一個 change「統一版號規則」。
- 不建立平台發版線：屬於第三個 change。
- 不改 Backend CD、Backend Go CD、共用部署 workflow 與 Deploy Test 的步驟：它們照舊以 Dockerfile 建置映像，Dockerfile 改了就自動套用；把建置步驟抽成共用 composite action 不在這次範圍。
- 不改 Web CI 與 Web 的部署方式。
- 不修改分支保護的必要檢查：PR 上的格式與 lint 問題改由自動修正 job 回報，Backend Go CI 的 `test` job 改名、gofmt 改由新的 `format` job 檢查；需要時由使用者在 GitHub 的 repo 設定自行調整。
- 不 bump `apps/backend-go/VERSION`：Go 映像內容不變，只有 CI 改變。
- 不處理「自動修正推回的 commit 不會再觸發 CI」這個既有限制（以 GITHUB_TOKEN 推送的 commit 不會觸發 workflow），Web CI 現在也一樣；這次只在文件寫明它對必要檢查的影響。改用 GitHub App 的安裝 token 推送、讓推回的 commit 正常觸發 CI，另開 change `02-push-autofix-with-app-token` 處理（需要使用者先建立 GitHub App 並存好 secret）。
- 不把 Web CI 的 `format-autofix` 加入修正 job 的排隊 group：同一個 PR 同時改到 Web 與後端時，Web 的修正推送仍可能和後端的撞車；Web CI 不在這次範圍，之後要處理時讓它使用同一個 group 名稱即可。
- 不在這個 change 讓必要檢查不受 paths 過濾影響（例如拿掉 `pull_request` 的 paths 過濾、改由判斷變更範圍的 job 決定其他 job 要不要執行）：四個 CI 都有同樣的問題，要用同一種設計，另開 change 處理，先以 `/spectra-discuss` 比較做法。
- 不處理其他 workflow 的第三方 action 固定方式：Web CI 可寫入的 `format-autofix` 用 `pnpm/action-setup@v5`、CD 用 `aws-actions/*` 的大版本 tag，都不在這次範圍；之後可比照 Backend CI 改以 SHA 固定。
- 不處理打包時 `/tmp` 空間不足的既有問題：6.1 驗收時一篇 34 張、共 181 MB 的文章，打包因 `EphemeralStorage`（512 MB）空間不足而失敗，正式環境的舊映像也以同樣錯誤失敗，與這次升級無關；另開 change 處理（例如加大 `EphemeralStorage` 或改變打包方式）。

## Impact

- Affected specs: none
- Affected code:
  - New:
    - `apps/backend/.python-version`
    - `apps/backend/uv.lock`（本機原本就有，但被忽略、從未納入版控）
    - `apps/backend/tests/test_build_config.py`（依主題拆成 `test_build_config_dockerfile.py`、`test_build_config_versions.py`、`test_build_config_ruff.py` 與共用的 `build_config_support.py`，原檔刪除）
  - Modified:
    - `apps/backend/pyproject.toml`
    - `apps/backend/.gitignore`
    - `apps/backend/Dockerfile`
    - `apps/backend/.dockerignore`
    - `apps/backend/src/data_models.py`
    - `apps/backend/tests/test_dockerignore.py`
    - `.github/workflows/backend-ci.yml`
    - `.github/workflows/backend-go-ci.yml`
    - `infra/contract/workflows/backend_ci_test.go`
    - `infra/contract/workflows/backend_go_ci_test.go`
    - `infra/contract/workflows/helpers_test.go`（依主題拆出六個 `*_rules_test.go`）
    - `apps/backend/README.md`
    - `apps/backend/docs/README_zh-TW.md`
    - `apps/backend/docs/README_en-US.md`
    - `apps/backend/CLAUDE.md`
    - `infra/README.md`
    - `README.md`
    - `CLAUDE.md`
    - `.github/workflows/deploy-test.yml`（只改註解）
    - `.archify/workflow-naver-github-workflows-20261204-075349/naver-github-workflows.html`
  - Removed:
    - `apps/backend/requirements.txt`
- Compatibility: no capability-level observable behavior changes。合併後 Backend CD 會以新的基底映像與 `uv.lock` 建出的映像部署正式環境：Playwright 從 1.55.0 升到 1.65.3（Chromium 跟著更新）、Python 從 3.10 升到 3.12、其他依賴從「建置當下的最新版」變成鎖定版本；三個 enum 改為 `StrEnum` 後，API 回應與 S3 裡的狀態字串、debug log 的輸出都和目前正式環境相同。合併前要先以 Deploy Test 在測試環境用多篇真實文章驗收擷取結果；Go 映像內容不變，Backend Go CD 會因版號未 bump 而略過。
