## Why

Backend CI 的 `lint-autofix`、Backend Go CI 的 `format-autofix` 與 Web CI 的 `format-autofix` 目前以 `GITHUB_TOKEN` 推回修正，GitHub 不會為這種推送建立新的 workflow run，所以自動修正成功後，PR 最新的 commit 上沒有任何檢查結果；設了分支保護的必要檢查時，PR 會停在「等待檢查回報」，要有人在本機再推一個 commit 才能合併，自動修正等於失去意義。01-align-backend-ci 在 PR 53 只先在文件寫明這個限制與暫時的做法，使用者決定（2026-12-05）另開這個 change，改用 GitHub App 的安裝 token 推送，讓推回的 commit 像一般推送一樣觸發 CI；使用者隨後決定（2026-12-05）Web CI 的修正 job 也一併改用同一個 App。

## What Changes

- 三個修正 job 在推送前以 `actions/create-github-app-token`（以 commit SHA 固定）產生 GitHub App 的安裝 token：Client ID 讀 repo 變數 `AUTOFIX_APP_CLIENT_ID`，私鑰讀 secret `AUTOFIX_APP_PRIVATE_KEY`，token 只要求 `contents: write`、只涵蓋這個 repo；checkout 改用這個 token，推回的 commit 會觸發 PR 上的所有 workflow。
- 三個修正 job 的 `GITHUB_TOKEN` 不再有寫入權限：後端兩個降為 `contents: read`，Web 的降為 `contents: read`、`packages: read`（安裝 GitHub Packages 上的私有套件仍要讀取權限）；寫入改由 App token 負責，三份 CI workflow 都不再有任何 job 以 `GITHUB_TOKEN` 寫入。
- 修正 commit 的作者改為 App 的 bot 身分（`<app-slug>[bot]`），和實際推送的身分一致。
- 變數或 secret 沒有設定時，修正 job 在產生 token 前就以白話的錯誤訊息失敗，說明要設定什麼，不推回任何修正。
- Web CI 的修正 job 補上和後端修正 job 相同的配套，讓讀得到私鑰的 job 符合同一套看守規則：只在來自本 repo 的 PR 上執行（fork 的 PR 拿不到 secret），push、手動執行與 fork 的 PR 格式不符時改由檢查 job 直接失敗；加入後端兩個修正 job 共用的排隊 concurrency group，三個修正 job 不會同時推送；`pnpm/action-setup` 改以 commit SHA 固定（兩個 job 用同一個）；不還原 pnpm 與 setup-node 的快取。
- `infra/contract/workflows` 的看守測試跟著調整：產生 App token 的步驟必須以 SHA 固定、只要求 `contents: write`、只涵蓋這個 repo（不允許 `owner` 輸入），而且只有修正 job 能讀到私鑰；修正 job 的 checkout 必須使用 App token；`GITHUB_TOKEN` 沒有任何 job 能寫入；讀得到私鑰的 job 一樣要以 SHA 固定第三方 action；修正 job 裡排在 checkout 之前的 run 步驟必須自己指定工作目錄（實作時發現的問題，見 design「checkout 之前的步驟在 repo 根目錄執行」）。Web CI 目前沒有看守測試，新增 `web_ci_test.go` 套用上述規則與 Web 的配套。
- `infra/README.md`、三份後端 README 與 `apps/web/CLAUDE.md`：拿掉「推回的 commit 不會觸發 CI，設了必要檢查時要再推一次」的暫時做法，改寫成 App token 的運作方式、使用者建立的 App 與設定，以及變數或 secret 缺少時的行為；`infra/README.md` 的 workflow 一覽表補上目前缺少的 Web CI 一列。
- 後端版號 patch bump（`uv version --bump patch`）：這個 change 修改 `.github/workflows/backend-ci.yml` 與 `apps/backend` 底下的 README，合併到 `main` 後會觸發 Backend CI 與 Backend CD，CD 在版號沒有 bump 時會失敗。
- Web 版號 patch bump（`apps/web/package.json` 由 1.8.0 改為 1.8.1）：依專案規範，CI 的改動屬於 patch；合併後 Web CD 會建立 `web-v1.8.1` 的 tag 與 Release（Web CD 不部署）。

## Non-Goals (optional)

- 不用個人 token（PAT）推送：個人 token 綁定個人帳號、會過期，權限也較難只限定在這個 repo。
- 不採用推回後以 `workflow_dispatch` 在新的 commit 上重跑 CI：要給修正 job 加上 `actions: write`，而且只補得到自己那個 workflow，Infra CI、PR AI Review 若列為必要檢查仍會卡住（01-align-backend-ci 的 design「修正推回的 commit 不會觸發 CI：這次只修正文件」已記錄這個取捨）。
- 不建立 GitHub App、不設定 repo 的變數與 secret，也不修改分支保護：這些由使用者在 GitHub 上操作（App 與設定已於 2026-12-05 完成，見 tasks 1.1 的記錄）。
- 不 bump `apps/backend-go/VERSION`：Backend Go CD 在版號沒有 bump 時只略過並輸出 notice，和 01-align-backend-ci 的做法相同。
- 不把 Web CI 其餘部分對齊後端 CI：檢查 job 的 checkout 改取 PR head 的 commit、workflow 層級的 concurrency、修正後先確認再推送，都不在這次範圍；需要時另開 change。

## Impact

- Affected specs: none
- Affected code:
  - New:
    - infra/contract/workflows/app_token_rules_test.go
    - infra/contract/workflows/web_ci_test.go
    - infra/contract/workflows/working_directory_rules_test.go
  - Modified:
    - .github/workflows/backend-ci.yml
    - .github/workflows/backend-go-ci.yml
    - .github/workflows/web-ci.yml
    - infra/contract/workflows/permission_rules_test.go
    - infra/contract/workflows/action_pinning_rules_test.go
    - infra/contract/workflows/push_verification_rules_test.go
    - infra/contract/workflows/autofix_rules_test.go
    - infra/contract/workflows/helpers_test.go
    - infra/contract/workflows/backend_ci_test.go
    - infra/contract/workflows/backend_go_ci_test.go
    - infra/README.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - apps/web/CLAUDE.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/web/package.json
  - Removed: (none)
- Compatibility: no capability-level observable behavior changes。GitHub App（`naverblog-image-downloader-autofix`）、repo 變數 `AUTOFIX_APP_CLIENT_ID` 與 secret `AUTOFIX_APP_PRIVATE_KEY` 已由使用者在 2026-12-05 設定完成；之後若移除這些設定，來自本 repo 的 PR 上有格式問題時修正 job 會失敗並說明缺少什麼。依賴的 01-align-backend-ci 已合併（PR #53，`2755273`）並封存（PR #54，`6d9067e`）。
