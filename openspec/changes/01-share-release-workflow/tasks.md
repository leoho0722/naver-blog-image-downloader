## 1. 搬移測試與抽出共用的發版流程

- [x] 1.1 把 `deploy-component.yml` 的一致性測試從 `infra/contract/workflows/backend_cd_test.go` 原樣搬到新的 `infra/contract/workflows/deploy_component_test.go`。搬的範圍是名稱以 `TestDeployComponentWorkflow` 開頭的測試、以 `loadBackendCD` 讀共用 workflow 內部步驟的 `TestBackendCD*` 測試，以及只有它們用到的常數與輔助函式。`backend_cd_test.go` 只留下檢查呼叫端 `backend-cd.yml` 的測試。測試名稱與斷言一律不改。驗證：在 `infra/contract` 執行 `go test ./workflows -list '.*'`，排序後的名稱清單和搬移前完全相同；devcontainer 內 `gofmt -l .` 沒有輸出、`go vet ./...` 與 `go test -race -count=1 ./workflows` 通過。
- [x] 1.2 [after: 1.1] 先寫看守測試並確認它失敗（因為 `release-component.yml` 還不存在）。新增 `infra/contract/workflows/release_component_test.go`，檢查以下內容，並把讀 release job 的既有測試改為讀新檔案：
  - `release-component.yml` 只接受 `workflow_call`，輸入、secret 與權限都照 design「release-component.yml 的介面」。
  - job 的 `if` 是四個來源條件，`runs-on` 是 `xcode-27`。
  - 步驟依序是 Validate release inputs、Checkout code、Verify commit is on main、Get commits since last release tag、Generate release notes、Verify deployed content still matches main before release、Create release。
  - Validate release inputs 只用 bash 3.2 語法，錯誤訊息不含輸入的原始值。
  - `deploy-component.yml` 的 `release` job：`needs: deploy`、`uses: ./.github/workflows/release-component.yml`、`with` 逐一對應 deploy job 輸出與 workflow 輸入、四個 `LKAI_*` 指名傳入、`permissions` 只有 `contents: write`。

  要改為讀新檔案的既有測試包括：
  - release 內容比對的位置、bash 3.2、讀兩次版號的三個測試
  - `TestBackendCDReleasesOnlyAfterDeploy`、`TestBackendCDReleaseNotesCoverDeployedPaths`
  - `TestPlatformCDReleasesOnlyAfterStackUpdate`、`TestBackendGoCDReleasesOnlyAfterStackUpdate`
  - `TestDeployComponentWorkflowReadVersionIsIdentical`（改成跨檔案比對）
  - `content_check_behavior_test.go` 的 `loadContentReleaseVerifyStep`

  驗證：`go test -race -count=1 ./workflows` 中這些測試失敗，失敗原因是找不到 `release-component.yml` 或 `release` job 沒有 `uses`，不是語法錯誤。
- [ ] 1.3 [after: 1.2] 新增 `.github/workflows/release-component.yml`，並把 `deploy-component.yml` 的 `release` job 改成呼叫它。release 的步驟原樣搬過去，只把讀 `needs.deploy.outputs.*` 的地方改成讀對應的輸入，再加上 Validate release inputs。`deploy-component.yml` 的檔頭說明改成描述巢狀呼叫，並說明本地 composite action 的例外仍然適用。不變的行為以 design 的 Implementation Contract 為準：tag 名稱、Release 標題、比對腳本與訊息逐字不變。驗證：1.2 的測試與 `content_check_behavior_test.go` 的行為測試全部通過；`actionlint` 對 `.github/workflows/` 沒有錯誤；以 `git diff` 確認比對腳本的本體逐字沒變，只改了 env 的來源。

## 2. 跨發版線的看守改成發版線表

- [ ] 2.1 [after: 1.3] 新增 `infra/contract/workflows/release_lines_test.go`，用發版線表 `releaseLines()` 逐對檢查 design 列出的八條跨線規則：
  - 表裡有 Backend、Backend Go、Platform 三條線，值從各自的呼叫端輸入讀出；Web 這一列只有 `webTagPrefix`。
  - 每條規則都要有一個反例測試：故意把兩條線的值設成重複或互相包含，確認那條規則會回報問題。

  刪除 `TestPlatformCDIsIndependentFromOtherReleaseLines`、`TestBackendGoCDIsIndependentFromBackendCD`、`TestBackendCDCallersPassSameRegion`，以及兩個 `...ConcurrencyGroupIsIndependent` 裡比較其他線的部分。驗證：
  - 在任務備註逐條列出每個被移除的斷言對應到哪條規則，沒有一條落空。
  - 反例測試全部回報預期的問題。
  - `go test -race -count=1 ./workflows` 通過。

## 3. 文件與完整檢查

- [ ] 3.1 [after: 2.1] 更新文件：
  - `infra/README.md`：在 workflow 一覽加上 `release-component.yml`，說明 release 現在是 `deploy-component.yml` 巢狀呼叫的 workflow。說明 Actions 畫面上的 job 名稱多了一層，例如「backend / release / Release Notes & GitHub Release」，手動補發與 `Re-run failed jobs` 的做法不變。
  - `CLAUDE.md`：把「共用 `.github/workflows/deploy-component.yml` 的部署內容比對」改成同時提到 `release-component.yml`。

  驗證：內容審閱。以 `git grep -n "release job"` 與 `git grep -n "deploy-component.yml"` 確認現行文件（`openspec/changes/archive` 與主 spec 的 `@trace` 除外）沒有描述已經不存在的位置。
- [ ] 3.2 [after: 3.1] 完整檢查：在 devcontainer `boring_dijkstra` 內對 `infra/contract` 執行 `gofmt -l .`（沒有輸出）、`go vet ./...` 與 `go test -race -count=1 ./...`（全部通過），在主機執行 `actionlint`（沒有錯誤）。再確認三條線的版號檔（`apps/backend/pyproject.toml`、`apps/backend-go/VERSION`、`infra/platform/VERSION`）和 main 相同，也就是沒有 bump。驗證：記錄四個指令的結果與版號檔的 `git diff --stat`（應該是空的）。
