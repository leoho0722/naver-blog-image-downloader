這個 change 平常放在 worktree `.spectra/worktrees/block-stale-same-version-release`（分支 `fix/block-stale-same-version-release`）。執行 `spectra` 指令時，才把 `openspec/changes/block-stale-same-version-release` 暫時移到主目錄，跑完立刻移回 worktree 再 commit。合約測試在 devcontainer 的 `infra/contract` 執行（`go` 在 `/usr/local/go/bin`）。

## 1. 先寫測試

- [x] 1.1 以行為測試描述需求「Release workflows deploy only the latest content of a version」，以及「Backend CD deploys production through CloudFormation」「Platform CD deploys the shared infrastructure through CloudFormation」「Skipped releases warn when the version declared on main has no tag」「Go releases deploy production through their own workflow」中修改過的略過情境。新增 `infra/contract/workflows/content_check_behavior_test.go`：沿用 `skip_steps_behavior_test.go` 的工具（`newRepoFixture`、`cloneAt`、步驟取出與 `run`、`requireOutputLines`），依步驟名稱取出 design 列出的三個新步驟（`Verify deployed content matches main`、`Verify deployed content still matches main`、`Warn if deployed content changed since the release tag`），在臨時 git repo 中實際執行。
  - **涵蓋範圍**：
    - 新需求的每個情境與範例（「Reject image sources outside the build context」由 1.2 涵蓋）。
    - 修改過的略過情境，以略過步驟實際執行：
      - `delivery-pipelines` 的「Skip an unchanged backend version」與它的範例「Template changed after backend-v2.0.2」：輸出 warning。
      - 「Merge a contract-only change without a version bump」：不輸出 warning。
      - 「Skip an unchanged platform version」：輸出 warning。
      - 「Stay quiet when the version on main is released」：部署內容相同時不輸出 warning。
      - `backend-ai-photo-parser` 的「Skip an unchanged Go version」：輸出 warning。
    - 每個測試上方加上 `// spectra-scenario: <capability> / <情境>`（範例再加 ` / <範例>`）。
  - **檢查內容**：結束碼、`::error::` 或 `::warning::` 的行數，以及列出的檔案。
  - **驗證**：在 workflow 還沒有新步驟之前執行 `go test -race -count=1 ./workflows`。新測試因為「找不到步驟」而失敗，這是預期的；其他測試通過。失敗的測試名稱記在這個任務底下。
- [x] 1.2 [after: 1.1] 以測試固定三條線的部署內容（需求「Backend CD deploys production through CloudFormation」「Platform CD deploys the shared infrastructure through CloudFormation」「Go releases deploy production through their own workflow」）。在 `image_inputs_behavior_test.go` 新增 `Validate inputs` 對 `image_source_paths` 的行為測試，實際執行腳本，下面每一種都要失敗：
  - 有映像時缺少 `image_source_paths`。
  - 沒有映像時有值。
  - 路徑不在 `build_context` 底下（例如 `apps/web/src`）。
  - 含 `..`。
  - 只有 `:(exclude)` 行。

  合法的三條線設定要通過，並輸出 design 列出的 `deploy_content_paths`。另外在 `backend_cd_test.go`、`backend_go_cd_test.go`、`platform_cd_test.go` 加入靜態看守：
  - 三條線傳入的 `image_source_paths` 等於 design 的表格，平台不傳。
  - build 與 deploy 兩份比對腳本逐字相同。
  - 三個新步驟的條件與位置：
    - `Verify deployed content matches main` 緊接在 `Extract version and check release tag` 之後。
    - `Verify deployed content still matches main` 緊接在 `Verify version is still declared on main` 之後。
    - `Warn if deployed content changed since the release tag` 緊接在 `Warn if main's version is unreleased` 之後。
  - 略過時的新步驟沒有 `exit 1` 與 `continue-on-error`。

  在 `image_source_paths` 涵蓋的 Validate inputs 情境上方加上 `// spectra-scenario: delivery-pipelines / Reject image sources outside the build context`。
  - **驗證**：`go test -race -count=1 ./workflows` 中，新加的測試因為輸入與步驟還不存在而失敗，這是預期的，記在這個任務底下。

  - 執行紀錄（1.1 與 1.2，2026-12-13，workflow 修改前，devcontainer 的 `infra/contract`）：`gofmt -l .` 沒有輸出，`go vet ./workflows` 通過；`go test -race -count=1 ./workflows` 有 27 個測試失敗，原因都是 workflow 還沒有新步驟、新輸入、`Validate inputs` 的新 env 或呼叫端的 `image_source_paths`（抽查訊息例如「job build 沒有名稱為 "Verify deployed content matches main" 的步驟」）：
    - 1.1 新檔 `content_check_behavior_test.go` 的 14 個測試。
    - 1.2 的 `Validate inputs` 行為測試 3 個、呼叫端 2 個、`deploy-component.yml` 靜態看守 5 個。
    - 依新設計更新的既有看守 3 個：`TestDeployComponentWorkflowInterface`、`TestDeployComponentWorkflowImageStepsNeedImage`、`TestDeployComponentValidateInputsRunsAllOrNoImageInputs`。
    - `TestPlatformCDPassesNoImageSourcePaths` 在修改前就通過（平台本來就不傳映像輸入），其他既有測試照舊通過。

## 2. 實作

- [x] 2.1 [after: 1.2] 照 design 的「部署內容由 stacks 與新輸入 image_source_paths 組成」，在 `deploy-component.yml` 完成輸入與輸出：
  - **新輸入**：`image_source_paths`，含正體中文的輸入說明，寫明要和 Dockerfile 與 `.dockerignore` 一致。
  - **`Validate inputs`**：加上 `id: inputs`，驗證 `image_source_paths`，並以多行輸出 `deploy_content_paths`。
  - **build job**：新增輸出 `deploy_content_paths`。
  - **呼叫端**：`backend-cd.yml` 與 `backend-go-cd.yml` 傳入 design 表格的值。
  - **驗證**：1.2 的測試通過。
  - 執行紀錄（2026-12-13）：`deploy-component.yml` 新增輸入 `image_source_paths`，`Validate inputs` 加 `id: inputs` 與 env `IMAGE_SOURCE_PATHS`，以 heredoc 輸出 `deploy_content_paths`，build job 新增同名輸出；`backend-cd.yml`、`backend-go-cd.yml` 傳入 design 表格的值，`platform-cd.yml` 只補註解。1.2 的 `Validate inputs` 行為測試、呼叫端與輸入看守通過（驗證結果見 2.3）。
- [x] 2.2 [after: 2.1] 照 design 的「要部署時，部署內容必須等於 origin/main」，新增 build job 的 `Verify deployed content matches main` 與 deploy job 的 `Verify deployed content still matches main`：
  - 兩份 `run` 腳本逐字相同，自己重新取得 `origin/main`。
  - 內容不同時輸出一行 `::error::` 並逐行列出檔案，以 1 結束。
  - 比對指令失敗時輸出 `::error::`，以 1 結束。
  - 腳本的正體中文註解說明為什麼失敗而不是略過。
  - **驗證**：1.1 中兩個步驟的行為測試與 1.2 的靜態看守通過。
  - 執行紀錄（2026-12-13）：build job 的 `Verify deployed content matches main`（緊接在 `Extract version and check release tag` 之後，`skip == 'false'`）與 deploy job 的 `Verify deployed content still matches main`（緊接在 `Verify version is still declared on main` 之後）的 `run` 腳本逐字相同；結束碼 1 時列出檔案並失敗，其他結束碼（比對指令失敗）也失敗。部署內容為空時同樣失敗（沒有 pathspec 的 `git diff` 會比對整棵樹；`Validate inputs` 已保證至少有一個 stack，正常不會發生）。1.1 的比對步驟行為測試通過（驗證結果見 2.3）。
- [x] 2.3 [after: 2.2] 照 design 的「略過時，部署內容和已發布的不同就輸出 warning」與需求「Skipped releases warn when the version declared on main has no tag」修改後的「Stay quiet」情境，新增 build job 的 `Warn if deployed content changed since the release tag`：
  - 內容不同時輸出一行 `::warning::`（tag 名稱、檔案數、要再 bump 版號），再逐行列出檔案。
  - 內容相同時只輸出一般文字。
  - 一定以 0 結束：會失敗的指令只寫在 `if` 的條件裡，沒有 `exit 1`，也不設 `continue-on-error`。
  - **驗證**：1.1 的略過情境測試與 1.2 的看守通過；`go test -race -count=1 ./...`（`infra/contract`）全部通過。
  - 執行紀錄（2026-12-13）：build job 新增 `Warn if deployed content changed since the release tag`（緊接在 `Warn if main's version is unreleased` 之後，`skip == 'true'`），`git diff` 只寫在 `if` 條件裡，結尾 `exit 0`，沒有 `continue-on-error`。devcontainer 的 `infra/contract`：`gofmt -l .` 沒有輸出，`go vet ./...` 通過，`go test -race -count=1 ./...` 6 個套件全部 ok（修改前失敗的 27 個測試全部轉為通過）。本機 actionlint 1.7.12（搭配 shellcheck 0.12.0）對這四個 workflow 沒有回報；唯一的回報是 `deploy-pages.yml` 既有的 SC2336，`main` 上同樣存在，與這個 change 無關。
- [ ] 2.4 [after: 2.3] 照 design 的「文件補上同版號的規則」，更新兩份文件：
  - **`infra/README.md`**：Backend CD 的失敗說明清單新增兩項：
    - 部署內容和 `main` 不同而失敗時的處理。
    - 略過時「部署內容和已發布的不同」warning 的意思，要再 bump 才會部署。
    - 同一處寫明 `image_source_paths` 要和 Dockerfile、`.dockerignore` 一起維護，Backend Go CD 與 Platform CD 小節沿用同一套說明。
  - **根目錄 `CLAUDE.md`**：「版號管理與發布流程」補上一句：版號已有 tag 時，部署內容的修正要再 bump；還沒有 tag 時，沿用同一個版號會由 `main` 最新 commit 的 CD run 部署。
  - **驗證**：內容檢查。以 `grep -n "部署內容" infra/README.md CLAUDE.md` 列出新增的段落，逐一確認和 design 的 Behavior 表一致。
  - 執行紀錄（2026-12-13）：`infra/README.md` 的 Backend CD「失敗時」新增三項：部署內容和 `main` 不同時失敗的處理（接在「版號不是 `main` 目前宣告的版號時失敗」之後）、略過時「部署內容和已發布的不同」的 warning、`image_source_paths` 要和 Dockerfile 與 `.dockerignore` 一起維護（這兩項接在既有的「略過的 run 可能帶 warning」之後）；Backend Go CD 與 Platform CD 各新增一項，沿用同一套說明並寫出各自的部署內容。根目錄 `CLAUDE.md` 在版號表格後補上同一個版號修正的規則。`grep -n "部署內容" infra/README.md CLAUDE.md` 列出 6 處，逐一對照 design 的 Behavior 表：要部署時內容不同就失敗、不建立 tag，略過時內容不同只輸出 warning 而 run 仍成功，只改測試或文件時沒有 warning，都一致。
- [ ] 2.5 [after: 2.4] 完整檢查，結果記在這個任務底下：
  - 在 devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./...`。
  - 以 Infra CI 使用的同一個 actionlint 版本檢查 `.github/workflows/`。
  - `spectra coverage block-stale-same-version-release` 沒有缺漏。
  - **驗證**：每個指令結束碼都是 0。

  - spectra-exclude: delivery-pipelines / Release a platform version / Take over the imported photo storage stack without changes | 這個範例沒有被這個 change 修改，只是跟著 MODIFIED 需求「Platform CD deploys the shared infrastructure through CloudFormation」整段帶進 delta spec；它描述的是 CloudFormation 接手已匯入的 `prod-photo-storage` 時沒有任何變更，合約測試無法觀察，要真實部署才看得到（`platform_cd_test.go` 開頭的註解已寫明沒有測試），當時已在 `move-photo-bucket-to-storage-stack` 的正式部署確認。
  - 執行紀錄（2026-12-13）：devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./...`，6 個套件全部 ok；以 Infra CI 同版本的 actionlint 1.7.12 檢查 `.github/workflows/`，devcontainer 內結束碼 0（沒有 shellcheck）。本機的 actionlint 1.7.12 搭配 shellcheck 0.12.0 只回報 `deploy-pages.yml` 既有的 SC2336，`main` 上同樣存在，與這個 change 無關。在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，結果見下一行。

## 3. 合併前後的確認

- [ ] 3.1 [after: 2.5] 合併前確認三條線 `main` 宣告的版號都已有 tag：`apps/backend/pyproject.toml` 對 `backend-v`、`apps/backend-go/VERSION` 對 `backend-go-v`、`infra/platform/VERSION` 對 `platform-v`，以 `git tag -l` 與 `gh release view` 查詢。
  - **驗證**：三組版號與 tag 記在這個任務底下。有任何一條線還沒有 tag 時，先等那條線部署完成再合併。
- [ ] 3.2 [after: 3.1] 合併後，記錄三條線各自下一次 CD run 新步驟的輸出。
  - **有 bump 的 run**：新步驟說明部署內容和 `main` 相同，部署照常完成。
  - **沒有 bump 的 run**：新步驟說明部署內容和 tag 相同，或輸出 warning 並列出還沒部署的檔案。
  - **驗證**：run 的連結與新步驟的輸出記在這個任務底下；部署或略過的結論和合併前的規則相同。
