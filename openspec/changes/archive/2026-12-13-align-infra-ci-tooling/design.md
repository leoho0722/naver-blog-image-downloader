## Context

- **cfn-lint 的現況**：
  - 三個 CI 的模板檢查 job 都是 Checkout code → Set up Python（`actions/setup-python@v6`，`3.12`）→ Install cfn-lint（`pip install "cfn-lint==1.61.0"`）→ 執行 cfn-lint。這三個 job 是 Backend CI 的模板檢查、Infra CI 的 `cfn-lint`、Platform CI 的 `template-lint`。
  - 看守測試除了 `TestCfnLintVersionMatchesAcrossCIs`（三處版本相同），`backend_ci_test.go`、`infra_ci_test.go`、`platform_ci_test.go` 也各自檢查自己的 `pip install` 鎖定了版本。
- **Infra CI 的現況**：`Infra Contract Tests` job 依序是 Check gofmt、Go vet、Run all infra contract tests。gofmt 不符時直接失敗。整份 workflow 只給 `contents: read`，沒有修正 job。
- **另外三個 CI 的修正 job**：Backend CI 的 `lint-autofix`、Backend Go CI 的 `format-autofix`、Web CI 的 `format-autofix` 是同一個形狀：
  - 唯讀的檢查 job 以 `continue-on-error` 執行檢查，輸出 `*_failed`。
  - 檢查 job 的最後一步「Fail if ... cannot be auto-fixed」只在 PR 以外或 fork 的 PR 失敗。
  - 修正 job 只在同 repo 的 PR、而且檢查失敗時執行：以 GitHub App（`naverblog-image-downloader-autofix`）的安裝 token checkout 與推送，修正後再檢查一次通過才推回。
  - 修正 job 共用 `autofix-pr-${{ github.event.pull_request.number }}` 的 job 層級 concurrency，`cancel-in-progress: false`。
- **看守規則**：`autofix_rules_test.go`、`push_verification_rules_test.go`、`app_token_rules_test.go`、`permission_rules_test.go` 有共用的看守函式（`requireAutofixFallback`、`requireNeedsOutputCondition`、`requirePushAfterVerification`、`requireAppTokenStep`、`requireCheckoutUsesAppToken`、`requireSetupCacheDisabled` 等），各 CI 的測試檔呼叫它們。
- **既有決策**：
  - change `01-align-backend-ci` 的「Lint 與格式修正拆成唯讀檢查與 PR 專用的修正 job」「兩個修正 job 共用排隊的 concurrency group」。
  - change `02-push-autofix-with-app-token` 的「GITHUB_TOKEN 降為唯讀，看守規則跟著改」「設定缺少時先失敗並說明」「修正 commit 的作者改為 App 的 bot」。
  這次的 Infra CI 修正 job 照這些決策做，不重新決定。

## Goals / Non-Goals

**Goals:**

- cfn-lint 的版號只寫在一處，升級時只改一個檔案。
- `infra/contract` 的 gofmt 問題在同 repo 的 PR 上自動修正，形狀與安全規則和另外三個修正 job 相同。

**Non-Goals:**

- 見 proposal 的 Non-Goals：不改 Node／pnpm、不改 CD、不換 cfn-lint 的安裝工具、不併入 #81 與 #132–#134、不在 Platform CI 加修正 job。

## Decisions

### cfn-lint 改由本地 composite action 安裝

- **做法**：新增 `.github/actions/setup-cfn-lint/action.yml`（`runs.using: composite`）。它依序執行：
  1. `actions/setup-python@v6`，`python-version: "3.12"`
  2. `pip install "cfn-lint==1.61.0"`（版號照舊）

  三個 CI 的模板檢查 job 把 Set up Python 與 Install cfn-lint 兩步換成一步 `uses: ./.github/actions/setup-cfn-lint`，放在 checkout 之後。
- **理由**：
  - CI 檢查的本來就是 checkout 出來的那個 commit，本地 action 從同一個 commit 載入，不會有「執行到別的版本」的問題（和 CD 刻意避開 composite action 的情況不同）。
  - 升級版號只改 action 一個檔案，Python 版本也一起集中。
  - action 只安裝工具，不需要任何權限或 secret。
- **觸發範圍**：版號只寫在 action 之後，只改 action 的 PR（例如升級 cfn-lint）必須仍會觸發執行 cfn-lint 的三個 CI，否則版號變更不經過任何檢查。三個 CI 的 push 與 pull_request 觸發路徑都加上 `.github/actions/setup-cfn-lint/**`（Infra CI 原本只監聽 `infra/**` 與 `.github/workflows/**`）。這是實作任務 1.2 時發現的缺口，2026-12-13 補成任務 1.3。
- **替代方案**：
  - 寫成 `infra/` 底下的版號檔或 requirements 檔，再由三處讀取：不採用。三個 workflow 仍各有一段安裝指令要保持一致；而且使用者的慣例是 Python 工具不用 requirements 檔。
  - 保持三處寫死、繼續由測試確認一致：不採用，issue #63 要求只寫一處。

### cfn-lint 的看守改成檢查 action 與使用處

- **新的檢查**：
  - `.github/actions/setup-cfn-lint/action.yml` 剛好有一個 `pip install` 指令，參數剛好有一個 `cfn-lint==X.Y.Z`。
  - Backend CI、Infra CI、Platform CI 的模板檢查 job 都有一步 `uses: ./.github/actions/setup-cfn-lint`，而且排在 checkout 之後、執行 cfn-lint 之前。
  - `.github/workflows/` 底下沒有任何步驟以 `pip install` 安裝 cfn-lint，也沒有步驟直接安裝 Python 再裝 cfn-lint。
- **移除或改寫的舊斷言**：`TestCfnLintVersionMatchesAcrossCIs`，以及三個測試檔裡「`pip install` 鎖定 cfn-lint 版本」的斷言。
- **失敗訊息**：只列出 workflow、job 與步驟名稱，不印出指令的原始內容，符合 #81 要求的遮蔽方向。

### Infra CI 改成檢查 job 與 PR 專用的修正 job

- **新增 `format` job（Infra Format Check）**：
  - `permissions: contents: read`、`timeout-minutes: 10`。
  - checkout `github.event.pull_request.head.sha || github.sha`，`persist-credentials: false`。
  - `actions/setup-go@v6` 以 `infra/contract/go.mod` 決定版本，`cache: false`。
  - Check gofmt（`id: gofmt_check`，`continue-on-error: true`，在 `infra/contract` 執行 `gofmt -l .`）。
  - 最後一步是 Fail if unformatted and cannot be auto-fixed，條件和訊息比照 Backend Go CI，路徑改為 `infra/contract`。
  - 輸出 `format_failed: ${{ steps.gofmt_check.outcome == 'failure' }}`。
- **新增 `format-autofix` job（Auto-fix gofmt (PR only)）**：步驟、權限、concurrency 與 Backend Go CI 的 `format-autofix` 相同，差別只有三處：
  - 工作目錄是 `infra/contract`
  - Go 版本檔是 `infra/contract/go.mod`
  - commit 訊息是 `style(infra): 自動修正程式碼格式 (gofmt)`
- **`Infra Contract Tests` 拿掉 Check gofmt**：保留 Go vet 與 Run all infra contract tests，比照 `TestBackendGoCITestJobSkipsGofmt`，看守測試確認它不再跑 gofmt。
- **理由**：「檢查 job 最後一步是不會自動修正時失敗」的看守規則（`autofixFallbackProblems`）要求失敗步驟是檢查 job 的最後一步，所以格式檢查要獨立成一個 job，不能留在跑測試的 job 裡。
- **App 推得動嗎**：App 沒有 Workflows 權限，但修正 commit 只改 `infra/contract` 底下的 `.go` 檔，不含 workflow 檔，推送不受影響。
- **觸發範圍**：Infra CI 監聽 `infra/**` 與 `.github/workflows/**`，所以只改 workflow 的 PR 也會跑 `format` job（約數十秒，這是估計，以第一個 PR 的實際時間為準）；沒有 Go 格式問題時 `format-autofix` 被略過。

### 共用的修正 job 排隊群組擴大到四個 workflow

- **做法**：Infra CI 的 `format-autofix` 使用同一個 `autofix-pr-${{ github.event.pull_request.number }}` group。四個 workflow 的註解改成「四個修正 job 排隊執行」。
- **註解要說明的事**：GitHub 同一個 group 只保留一個等待中的 job，第三、第四個排進來時，前一個等待的會被取消。補救方式沿用 `infra/README.md` 現有的說明：推回的 commit 會觸發新的 run 重新判斷，否則手動重跑。
- **Platform CI 的註解**：「不加自動修正 job：infra/contract 的 gofmt 由 Infra CI 檢查，自動修正排在第二批」改成「由 Infra CI 檢查並在 PR 上自動修正」。
- **替代方案**：給 Infra CI 另一個 group。不採用：四個修正 job 都推到同一個 PR 分支，不排隊的話後推的那個會因為遠端已有新 commit 而被拒。

## Implementation Contract

**可觀察的行為：**

- 三個 CI 的模板檢查結果和現在相同：一樣的 cfn-lint 版本與 Python 版本，檢查一樣的模板。
- 來自本 repo 的 PR 改到 `infra/contract` 的 Go 檔而格式不符時：
  - Infra CI 的 `format` job 成功（問題交給修正 job）。
  - `format-autofix` 以 App 的 bot 身分推回 `style(infra): 自動修正程式碼格式 (gofmt)`，推回的 commit 觸發新的 Infra CI run，新 run 的 `format` 通過。
- push 到 main、手動執行或 fork 的 PR 格式不符時，`format` job 失敗，訊息要求在 `infra/contract` 執行 `gofmt -w .`。
- 修正後仍有問題（例如語法錯誤）時，`format-autofix` 不推回任何東西並失敗。

**驗收：**

- 看守測試：
  - `infra_ci_test.go` 新增 Infra CI 的 `format`、`format-autofix` 測試，呼叫共用的看守函式，涵蓋不會自動修正時失敗、`if` 對上輸出、App token、checkout 用 App token、先檢查再推送、快取關閉、第三方 action 以 SHA 固定、排隊群組、私鑰只在修正 job、GITHUB_TOKEN 沒有寫入權限。
  - `Infra Contract Tests` 不再跑 gofmt。
  - cfn-lint 改成檢查 action。
- 在 devcontainer `boring_dijkstra` 內，`infra/contract` 的 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...` 通過；主機上 `actionlint` 沒有錯誤。
- 在這個 change 自己的 PR 上實測一次自動修正（tasks 4.1）。

**範圍：**

- **範圍內**：本 change proposal 的 Impact 列出的檔案。
- **範圍外**：CD workflow、Web 的工具版本、cfn-lint 的安裝工具與版本、Platform CI 的工作內容（只改註解與 cfn-lint 的安裝方式）。

capability-level observable behavior is unchanged。

## Risks / Trade-offs

- [四個修正 job 共用一個 group，等待中的被取消的機會變高] → 沿用現有的補救說明（新的推送或手動重跑）。只有同一個 PR 同時有兩種以上格式問題時才會遇到。
- [composite action 的 `actions/setup-python` 沒有以 SHA 固定] → 和現在三個 job 的寫法相同（都用 `@v6`），這三個 job 只有讀取權限、不碰 secret；以 SHA 固定第三方 action 的規則只要求會推回 repo 的 job，不適用。
- [和 `02-align-web-delivery-pipeline` 都會改 `.github/workflows/web-ci.yml`] → 這個 change 只改 format-autofix 的排隊註解，02 改 Node／pnpm 的步驟，位置不同。後合併的那個以 `gh pr update-branch` 更新即可。
- [和 #81 都會改 cfn-lint 的看守] → 這個 change 先把看守改成檢查 action，並採用不印原始值的寫法；#81 之後只需要確認這部分已經符合。

## Migration Plan

1. 先寫 cfn-lint 的新看守並確認失敗，再新增 action、改三個 CI。
2. 先寫 Infra CI 修正 job 的看守並確認失敗，再改 `infra-ci.yml` 與四個 workflow 的註解。
3. 更新文件，完整檢查，開 PR 後在 PR 上實測一次自動修正，確認後再合併。

**回復方式**：revert 這個 PR。不涉及部署與 AWS。

## Open Questions

（無。）
