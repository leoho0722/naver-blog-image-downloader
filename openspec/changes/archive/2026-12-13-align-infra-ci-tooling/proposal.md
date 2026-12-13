## Why

#63（CI/CD 對齊第二批）裡有兩項和發版流程無關的 CI 整理，拆成這個獨立的 change，可以和 `01-share-release-workflow`、`02-align-web-delivery-pipeline` 同時進行：

- **cfn-lint 的版號寫在三處**：Backend CI、Infra CI、Platform CI 各寫一次 `pip install "cfn-lint==1.61.0"`，靠 `infra/contract/workflows/infra_ci_test.go` 的 `TestCfnLintVersionMatchesAcrossCIs` 確認三處相同，升級時三處要一起改。這件事在 change `01-align-backend-ci` 與 `04-add-platform-release-line` 的 Non-Goals 都已排給第二批。
- **`infra/contract` 的 Go 格式沒有自動修正**：Infra CI 的 `Infra Contract Tests` job 檢查 `gofmt`，不符就直接失敗。Backend CI（Ruff）、Backend Go CI（gofmt）、Web CI（Prettier）在同 repo 的 PR 上都會由修正 job 以 GitHub App 的 token 推回修正。`01-align-backend-ci` 的 Non-Goals 也把這項排給第二批。

## What Changes

- 新增本地 composite action `.github/actions/setup-cfn-lint/action.yml`：先安裝 Python 3.12，再安裝鎖定版本的 cfn-lint。版號只寫在這裡。Backend CI、Infra CI、Platform CI 的模板檢查 job 改成在 checkout 之後使用它，不再各自安裝。
- 看守測試改成檢查：
  - action 裡剛好有一個 `cfn-lint==X.Y.Z`。
  - 三個 CI 的模板檢查 job 都使用這個 action。
  - 整個 `.github/workflows/` 沒有任何步驟直接以 pip 安裝 cfn-lint。
- Infra CI 比照 Backend Go CI 改成兩段式：
  - 新增唯讀的 `format` job（Infra Format Check）。它檢查 `infra/contract` 的 `gofmt`；問題留給修正 job 處理，只有「這次不會自動修正」時（不是 PR，或 PR 來自 fork）才失敗。
  - 新增 `format-autofix` job，只在同 repo 的 PR、而且格式不符時執行。它以 GitHub App 的安裝 token 執行 `gofmt -w`，再確認沒有剩下的問題，才 commit 並推回 PR 分支。
  - `Infra Contract Tests` job 拿掉 gofmt 檢查，保留 `go vet` 與測試。
- 修正 job 共用的 concurrency group（`autofix-pr-<PR 編號>`）變成四個 workflow 共用。Backend CI、Backend Go CI、Web CI 的註解從「三個」改成「四個」，Platform CI「自動修正排在第二批」的註解也一起更新。
- 文件同步：`infra/README.md` 的 CI 一覽、修正 job 的說明、cfn-lint 版號的位置，以及 `README.md` 的 CI 表。

## Non-Goals (optional)

- 不改 Node 與 pnpm 的版本寫法（`02-align-web-delivery-pipeline` 處理），也不改 `github-scripts-test.yml`。
- 不改發版流程與任何 CD workflow（`01-share-release-workflow`、`02-align-web-delivery-pipeline` 處理）。
- 不把 cfn-lint 改成用 uv 或 requirements 檔安裝。安裝方式維持 pip 與 Python 3.12，只把版號集中到一處；換安裝工具會同時改變 CI 的執行環境，不在這次的範圍。
- 不併入 #81（CI 看守與維運文件補強），也不併入 #132、#133、#134（部署內容比對的強化）。和它們重疊的檔案：
  - #81：`infra/contract/workflows/infra_ci_test.go`、`platform_ci_test.go`（#81 要求「Platform CI 的 cfn-lint 版本檢查」的失敗訊息不印出原始輸入值，這個 change 會改寫同一批 cfn-lint 看守，建議由這個 change 一併遵守不印原始值的寫法）、`infra/README.md`
  - #132、#133、#134：沒有重疊（它們改的是 `deploy-component.yml` 與 CD 的測試）
- 不在 Platform CI 加修正 job。`infra/contract` 的格式統一由 Infra CI 檢查與修正；Platform CI 只讀取，不推回任何東西。

## Impact

- Affected specs: none
- Affected code:
  - New:
    - .github/actions/setup-cfn-lint/action.yml
    - infra/contract/workflows/cfn_lint_rules_test.go
  - Modified:
    - .github/workflows/backend-ci.yml
    - .github/workflows/infra-ci.yml
    - .github/workflows/platform-ci.yml
    - .github/workflows/backend-go-ci.yml
    - .github/workflows/web-ci.yml
    - infra/contract/workflows/infra_ci_test.go
    - infra/contract/workflows/backend_ci_test.go
    - infra/contract/workflows/platform_ci_test.go
    - infra/contract/workflows/action_pinning_rules_test.go
    - infra/contract/workflows/app_token_rules_test.go
    - infra/contract/workflows/autofix_rules_test.go
    - infra/contract/workflows/permission_rules_test.go
    - infra/contract/workflows/working_directory_rules_test.go
    - infra/README.md
    - README.md
  - Removed: (none)
- Compatibility: no capability-level observable behavior changes。不修改任何 CD 的邏輯，但擴大了會觸發 CD 的變更範圍：Backend CI 與 Platform CI 的 push 路徑多了 `.github/actions/setup-cfn-lint/**`，所以只改這個 action 的 commit 合併到 `main` 後，也會跑這兩個 CI，成功後照常觸發 Backend CD 與 Platform CD。版號已發布時 CD 會略過並輸出 notice；`main` 上宣告的版號還沒發布時，CD 會照常部署那個版號（和其他會觸發 CI 的變更相同）。開發者在 PR 上會看到 `infra/contract` 的格式問題被自動修正，不再直接失敗。三個元件的版號都不 bump，因為只改 CI 與測試。
