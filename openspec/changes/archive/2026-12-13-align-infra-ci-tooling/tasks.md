## 1. cfn-lint 改由本地 composite action 安裝

- [x] 1.1 依 design「cfn-lint 的看守改成檢查 action 與使用處」先改寫看守測試並確認失敗：
  - 新增檢查：`.github/actions/setup-cfn-lint/action.yml` 剛好鎖定一個 `cfn-lint==X.Y.Z`；Backend CI、Infra CI、Platform CI 的模板檢查 job 在 checkout 之後、執行 cfn-lint 之前使用 `./.github/actions/setup-cfn-lint`；`.github/workflows/` 沒有任何步驟以 pip 安裝 cfn-lint。
  - 移除 `TestCfnLintVersionMatchesAcrossCIs`，以及 `backend_ci_test.go`、`infra_ci_test.go`、`platform_ci_test.go` 裡「`pip install` 鎖定版本」的斷言。
  - 失敗訊息只列 workflow、job 與步驟名稱。

  驗證：在 devcontainer `boring_dijkstra` 的 `infra/contract` 執行 `go test -race -count=1 ./workflows -run 'CfnLint|TemplateLint'`，新測試失敗，原因是 action 還不存在，不是編譯錯誤。
- [x] 1.2 [after: 1.1] 依 design「cfn-lint 改由本地 composite action 安裝」實作：新增 `.github/actions/setup-cfn-lint/action.yml`（Python `3.12`、`cfn-lint==1.61.0`），三個 CI 的模板檢查 job 改用它，並刪除各自的 Set up Python 與 Install cfn-lint 兩步。cfn-lint 的版本與檢查的模板都不變。驗證：1.1 的測試通過；`actionlint` 沒有錯誤；以 `git grep -n "cfn-lint==" .github` 確認只剩 action 一處。
- [x] 1.3 [after: 1.2, 2.1] 依 design「cfn-lint 改由本地 composite action 安裝」的觸發範圍，讓只改 action 的 PR 也會觸發三個 CI：Backend CI、Infra CI、Platform CI 的 push 與 pull_request 觸發路徑都加上 `.github/actions/setup-cfn-lint/**`（Backend CI、Platform CI 加在各自 workflow 檔那一行之後，Infra CI 加在 `.github/workflows/**` 之後），並同步更新 `backend_ci_test.go` 的 `backendCITriggerPaths`、`TestPlatformCITriggerPaths` 與 `TestInfraCITriggers` 的預期清單。驗證：三個觸發測試的預期清單都包含這個路徑且在 devcontainer 通過；`actionlint` 沒有錯誤。

## 2. Infra CI 的格式自動修正

- [x] 2.1 依 design「Infra CI 改成檢查 job 與 PR 專用的修正 job」與「共用的修正 job 排隊群組擴大到四個 workflow」先寫看守測試並確認失敗。在 `infra_ci_test.go` 新增 `format` 與 `format-autofix` 的測試，呼叫共用的看守函式，涵蓋：
  - 不會自動修正時失敗（`requireAutofixFallback`）
  - `if` 對上 `format_failed` 輸出（`requireNeedsOutputCondition`）
  - App token 與以它 checkout（`requireAppTokenStep`、`requireCheckoutUsesAppToken`）
  - 先檢查再推送（`requirePushAfterVerification`）
  - setup-go 關閉快取（`requireSetupCacheDisabled`）
  - 第三方 action 以 SHA 固定
  - `autofixQueueGroup`
  - 私鑰只在修正 job、GITHUB_TOKEN 沒有寫入權限

  另外確認 `Infra Contract Tests` 不再跑 gofmt，並調整 `TestInfraCIContractFormatAndVet` 讓 vet 留在原 job。驗證：`go test -race -count=1 ./workflows -run InfraCI` 中新測試失敗，原因是 `infra-ci.yml` 還沒有這兩個 job。
- [x] 2.2 [after: 1.2, 1.3, 2.1] 實作 Infra CI 的格式自動修正：
  - 在 `.github/workflows/infra-ci.yml` 新增 `format` 與 `format-autofix` job，並從 `Infra Contract Tests` 移除 Check gofmt。
  - 修正 commit 的訊息是 `style(infra): 自動修正程式碼格式 (gofmt)`。
  - Backend CI、Backend Go CI、Web CI 的排隊群組註解改成四個 workflow，Platform CI 檔頭關於自動修正的註解同步更新。

  驗證：2.1 的測試與既有的 Backend CI、Backend Go CI、Web CI 看守都通過；`actionlint` 沒有錯誤。

## 3. 文件與完整檢查

- [x] 3.1 [after: 2.2] 更新文件：
  - `infra/README.md`：CI 一覽的 Infra CI 列、修正 job 的說明（四個 job 排隊、Infra CI 的修正範圍是 `infra/contract`）、Platform CI 段落中「沒有自動修正 job」的說法，以及 cfn-lint 版號的位置（改成 `.github/actions/setup-cfn-lint/action.yml`，拿掉「三處一起改」）。
  - `README.md`：CI 表的 Infra CI 列。

  驗證：內容審閱。以 `git grep -n "cfn-lint==1"` 與 `git grep -n "三處一起改"` 確認現行文件（`openspec/changes/archive` 與主 spec 的 `@trace` 除外）沒有過時的說法。
- [x] 3.2 [after: 3.1] 完整檢查：在 devcontainer `boring_dijkstra` 內對 `infra/contract` 執行 `gofmt -l .`（沒有輸出）、`go vet ./...`、`go test -race -count=1 ./...`，在主機執行 `actionlint`，並確認 `apps/backend/pyproject.toml`、`apps/backend-go/VERSION`、`infra/platform/VERSION`、`apps/web/package.json` 都沒有 bump。驗證：記錄每個指令的結果，全部通過，版號檔的 `git diff --stat` 是空的。

  > 3.2 檢查紀錄（2026-12-13，commit `829cfaa`）：
  > - devcontainer `boring_dijkstra` 內 `infra/contract`：`gofmt -l .` 沒有輸出；`go vet ./...` 通過；`go test -race -count=1 ./...` 六個套件全部 ok。
  > - 主機 `actionlint`：`.github/workflows/` 中除了 `deploy-pages.yml` 之外都沒有錯誤。`deploy-pages.yml` 的 SC2336 在 `origin/main` 就有，這個 change 沒有改動那個檔案（`git diff origin/main -- .github/workflows/deploy-pages.yml` 為空），留給 `02-align-web-delivery-pipeline` 改寫 Deploy Pages 時處理。
  > - `git diff origin/main --stat -- apps/backend/pyproject.toml apps/backend-go/VERSION infra/platform/VERSION apps/web/package.json` 為空，四個版號檔都沒有 bump。
  > - 重跑（2026-12-13）：PR #146（`01-share-release-workflow`）合併為 `af253ef` 之後，把這個分支 rebase 到它上面（只有 `README.md` 與 `infra/README.md` 的表格衝突：發版 workflow 的列取 #146，Infra CI 的列取這個 change），在結果 `b61bc3a` 上重跑上面三項，結果相同（新的 `release-component.yml` 也通過這個 change 的 cfn-lint、權限與 action 固定版本等看守）。

## 4. 在 PR 上實測

- [x] 4.1 [after: 3.2] 開 PR 之後實測一次自動修正，結果記在本任務備註：
  - 推一個只在 `infra/contract` 某個 Go 檔多加不符 gofmt 縮排的 commit。
  - 觀察 Infra CI：`format` job 成功、`format-autofix` 推回 `style(infra): 自動修正程式碼格式 (gofmt)`、推回的 commit 觸發的 Infra CI 全部通過。
  - 確認自動修正把檔案改回原樣：`git diff <實測前的 commit> <PR 最新的 commit>` 沒有輸出。

  > 4.1 實測紀錄（2026-12-13，PR #144）：
  > - 實測前的 commit：`fb1a5dc`。推送 `9755a0e`，把 `infra/contract/account/identifiers_test.go` 一行 import 的 tab 縮排改成空白。
  > - `9755a0e` 的 Infra CI（run 49117280827）：`Format Check` 成功；`Auto-fix gofmt (PR only)` 成功，由 `naverblog-image-downloader-autofix[bot]` 推回 `09ce48e style(infra): 自動修正程式碼格式 (gofmt)`。其餘 job 都成功。
  > - `09ce48e` 觸發的 Infra CI（run 49117332507）：`Format Check`、`Infra Contract Tests`、`CloudFormation Lint`、`Workflow Lint` 都成功，`Auto-fix gofmt (PR only)` 因為沒有格式問題而略過。
  > - `git diff fb1a5dc 09ce48e` 沒有輸出，自動修正把檔案改回原樣。
  > - 實測之後，依 `/spectra-review` 的建議把 Infra CI 的兩個 job 顯示名稱改成 `Infra Format Check` 與 `Auto-fix infra gofmt (PR only)`（原本和 Backend Go CI 同名，設必要檢查時會分不出來）；上面的紀錄保留實測當時的名稱。
