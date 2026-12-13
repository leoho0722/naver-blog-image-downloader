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
- [x] 2.4 [after: 2.3] 照 design 的「文件補上同版號的規則」，更新兩份文件：
  - **`infra/README.md`**：Backend CD 的失敗說明清單新增兩項：
    - 部署內容和 `main` 不同而失敗時的處理。
    - 略過時「部署內容和已發布的不同」warning 的意思，要再 bump 才會部署。
    - 同一處寫明 `image_source_paths` 要和 Dockerfile、`.dockerignore` 一起維護，Backend Go CD 與 Platform CD 小節沿用同一套說明。
  - **根目錄 `CLAUDE.md`**：「版號管理與發布流程」補上一句：版號已有 tag 時，部署內容的修正要再 bump；還沒有 tag 時，沿用同一個版號會由 `main` 最新 commit 的 CD run 部署。
  - **驗證**：內容檢查。以 `grep -n "部署內容" infra/README.md CLAUDE.md` 列出新增的段落，逐一確認和 design 的 Behavior 表一致。
  - 執行紀錄（2026-12-13）：`infra/README.md` 的 Backend CD「失敗時」新增三項：部署內容和 `main` 不同時失敗的處理（接在「版號不是 `main` 目前宣告的版號時失敗」之後）、略過時「部署內容和已發布的不同」的 warning、`image_source_paths` 要和 Dockerfile 與 `.dockerignore` 一起維護（這兩項接在既有的「略過的 run 可能帶 warning」之後）；Backend Go CD 與 Platform CD 各新增一項，沿用同一套說明並寫出各自的部署內容。根目錄 `CLAUDE.md` 在版號表格後補上同一個版號修正的規則。`grep -n "部署內容" infra/README.md CLAUDE.md` 列出 6 處，逐一對照 design 的 Behavior 表：要部署時內容不同就失敗、不建立 tag，略過時內容不同只輸出 warning 而 run 仍成功，只改測試或文件時沒有 warning，都一致。
- [x] 2.5 [after: 2.4] 完整檢查，結果記在這個任務底下：
  - 在 devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./...`。
  - 以 Infra CI 使用的同一個 actionlint 版本檢查 `.github/workflows/`。
  - `spectra coverage block-stale-same-version-release` 沒有缺漏。
  - **驗證**：每個指令結束碼都是 0。

  - spectra-exclude: delivery-pipelines / Release a platform version / Take over the imported photo storage stack without changes | 這個範例沒有被這個 change 修改，只是跟著 MODIFIED 需求「Platform CD deploys the shared infrastructure through CloudFormation」整段帶進 delta spec；它描述的是 CloudFormation 接手已匯入的 `prod-photo-storage` 時沒有任何變更，合約測試無法觀察，要真實部署才看得到（`platform_cd_test.go` 開頭的註解已寫明沒有測試），當時已在 `move-photo-bucket-to-storage-stack` 的正式部署確認。
  - 執行紀錄（2026-12-13）：devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./...`，6 個套件全部 ok；以 Infra CI 同版本的 actionlint 1.7.12 檢查 `.github/workflows/`，devcontainer 內結束碼 0（沒有 shellcheck）。本機的 actionlint 1.7.12 搭配 shellcheck 0.12.0 只回報 `deploy-pages.yml` 既有的 SC2336，`main` 上同樣存在，與這個 change 無關。在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，結果 `annotated: 34, excluded: 1, missing: 0`，排除的範例與理由見上面的 `spectra-exclude`。

## 3. 合併前後的確認

- [x] 3.1 [after: 7.4] 合併前確認三條線 `main` 宣告的版號都已有 tag：`apps/backend/pyproject.toml` 對 `backend-v`、`apps/backend-go/VERSION` 對 `backend-go-v`、`infra/platform/VERSION` 對 `platform-v`，以 `git tag -l` 與 `gh release view` 查詢。
  - **驗證**：三組版號與 tag 記在這個任務底下。有任何一條線還沒有 tag 時，先等那條線部署完成再合併。
  - 執行紀錄（2026-12-13，合併 PR #131 前）：`main` 宣告 backend `2.1.7`、backend-go `1.0.6`、platform `1.1.1`；`git tag -l` 與 `gh release view` 都找到 `backend-v2.1.7`（Release 發布於 10:03:13Z）、`backend-go-v1.0.6`（10:14:56Z）與 `platform-v1.1.1`（2026-12-09 09:44:48Z）。`main` 上沒有排隊或執行中的 run。
- 3.2（2026-12-13 擁有者決定取消 Backend 線的紀錄；Backend Go 與 Platform 兩條線已記錄）[after: 3.1] 合併後，記錄三條線各自下一次 CD run 新步驟的輸出。
  - **有 bump 的 run**：新步驟說明部署內容和 `main` 相同，部署照常完成。
  - **沒有 bump 的 run**：新步驟說明部署內容和 tag 相同，或輸出 warning 並列出還沒部署的檔案。
  - **驗證**：run 的連結與新步驟的輸出記在這個任務底下；部署或略過的結論和合併前的規則相同。
  - 執行紀錄（2026-12-13，PR #131 合併成 `eb7082d` 之後）：
    - Backend Go：Backend Go CD run 49102651235（https://github.com/leoho0722/naver-blog-image-downloader/actions/runs/49102651235）沒有 bump，結論 `success`。`Verify deployed content matches main` 照預期略過，`Warn if deployed content changed since the release tag` 輸出一般文字「部署內容和 backend-go-v1.0.6 相同，沒有還沒部署的變更」，沒有 warning；Build、Release 與 Deploy 都略過，和合併前的規則相同。
    - Backend、Platform：這次合併只觸發 Infra CI 與 Backend Go CI，沒有觸發 Backend CD 與 Platform CD；等它們下一次執行時再補記（#73 合併後的 Platform CD 會是 platform 那條線的第一筆）。
    - Platform：#73 的 PR #126 合併成 `e22f717`（bump 到 `1.2.0`）後，Platform CD run 49107522282（https://github.com/leoho0722/naver-blog-image-downloader/actions/runs/49107522282）結論 `success`。build 的 `Verify deployed content matches main` 與 deploy 的 `Verify deployed content still matches main` 都輸出「部署內容和 main 目前的內容相同」，接著更新兩個 stack；release 的 `Verify deployed content still matches main before release` 輸出「部署內容和 main 目前的內容相同，接著建立 tag 與 Release」，`platform-v1.2.0` 於 12:09:45Z 發布。部署照常完成，和合併前的規則相同。
    - Backend：仍待 Backend CD 下一次執行。
  - 取消的理由（2026-12-13，擁有者決定）：三條線共用 `.github/workflows/deploy-component.yml` 的同一組步驟，略過路徑（Backend Go）與部署路徑（Platform）都已在正式的 run 實際執行並記錄；Backend 線只差呼叫端的輸入值，由 `infra/contract/workflows` 的合約與行為測試涵蓋。Backend CD 只有後端檔案改動才會觸發、沒有手動觸發的入口，為了這筆紀錄等待沒有必要。Backend 線的部分不算完成。

## 4. PR #131 審查修正

PR #131 的 `/code-review high` 指出兩個會讓部署判斷出錯的問題，依 design 的「略過時先確認 tag 所在 commit 比較舊，才輸出 warning」與「release job 建立 tag 前再比對一次」修正。同一個 PR 的 LKAIKit 審查另外指出 Python 的部署內容漏了 `apps/backend/.dockerignore`（design 的「部署內容由 stacks 與新輸入 image_source_paths 組成」），以及 release 比對之後仍有的時間窗要寫進文件（design 的 Risks），一起在這組處理。3.1 移到這組之後。

- [x] 4.1 [after: 2.5] 先寫失敗的測試，描述兩個新情境與修改過的需求文字：
  - **行為測試**（`content_check_behavior_test.go`，沿用既有的臨時 repo 與步驟執行工具）：
    - `Warn if deployed content changed since the release tag`：A、B 同版號、B 改了 `apps/backend/src/app.py`，tag 建在 B、HEAD 是 A 時，以 0 結束、沒有 `::warning::`，並有一行一般文字寫出 tag 名稱、說明已包含這次的內容（情境「Stay quiet when the release tag is on a newer commit」與範例「An older commit skipped after backend-v2.1.8 was created on a newer commit」）。tag 建在和 HEAD 分岔的 commit 上時，以 0 結束並輸出一行「無法比對」的 `::warning::`。既有「tag 較舊而內容不同就輸出 warning」的測試照舊通過。
    - `Verify deployed content matches main`：Python 線 A bump `apps/backend/pyproject.toml` 到 `2.1.8`、B 沿用 `2.1.8` 只改 `apps/backend/.dockerignore` 時以 1 結束，並列出 `apps/backend/.dockerignore`（情境「Do not deploy content that main has replaced under the same version」的範例「A .dockerignore fix merged before the backend release」）。
    - 新步驟 `Verify deployed content still matches main before release`：內容和 `origin/main` 相同時以 0 結束；A bump `apps/backend-go/VERSION` 到 `1.0.7`、B 沿用 `1.0.7` 改 `apps/backend-go/article.go` 時以 1 結束，只有一行 `::error::`，並列出 `apps/backend-go/article.go`（情境「Do not create the release when main changed during the deployment」與範例「A Go fix merged during the stack update」）；B 只改 `apps/backend-go/article_test.go` 時以 0 結束；取不到 `origin/main`、沒有部署內容的路徑時以 1 結束。
  - **靜態看守**（放在鎖住 `deploy-component.yml` 結構的既有測試檔）：
    - release job 的新步驟緊接在 `Generate release notes` 之後、`Create release` 之前，env `DEPLOY_CONTENT_PATHS` 是 `${{ needs.deploy.outputs.deploy_content_paths }}`。
    - deploy job 的輸出 `deploy_content_paths` 是 `${{ needs.build.outputs.deploy_content_paths }}`，`release` 的 `needs` 仍只有 `deploy`。
    - release job 的新步驟不含 `mapfile`、`readarray`、`declare -A`、`local -n`。
    - 鎖住 deploy job 輸出清單或 release job 步驟順序的既有測試，依新的輸出與步驟更新，不放寬其他斷言。
    - Backend CD 傳入的 `image_source_paths` 等於 design 表格新的值（多了 `apps/backend/.dockerignore`）；行為測試裡 Python 線的部署內容也一起更新。
  - 每個測試上方加上 `// spectra-scenario: <capability> / <情境>`（範例再加 ` / <範例>`）。
  - **驗證**：workflow 修改前，在 devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./workflows`，新測試因為步驟、輸出或判斷還不存在而失敗，這是預期的；失敗的測試名稱與數量記在這個任務底下，其他測試通過。
  - 執行紀錄（2026-12-13，workflow 修改前，devcontainer 的 `infra/contract`）：`gofmt -l .` 沒有輸出，`go vet ./workflows` 通過；`go test -race -count=1 ./workflows` 有 11 個測試失敗，原因都符合預期，其他測試通過：
    - `TestContentWarnStaysQuietWhenTagIsOnNewerCommit`、`TestContentWarnReportsUndeterminableWhenTagDiverges`：現行的略過步驟在 tag 較新或分岔時仍輸出「要再 bump」的 warning 與檔案清單。
    - `TestContentReleaseVerifyPassesWhenContentMatchesMain`、`TestContentReleaseVerifyFailsWhenMainChangedDuringDeployment`、`TestContentReleaseVerifyFetchesMainItself`、`TestContentReleaseVerifyIgnoresFilesOutsideDeployedContent`、`TestContentReleaseVerifyFailsWhenComparisonFails`、`TestDeployComponentWorkflowReleaseContentCheckPlacement`、`TestDeployComponentWorkflowReleaseContentCheckUsesBash32Syntax`：release job 找不到 `Verify deployed content still matches main before release`。
    - `TestBackendCDCallerPassesImageSourcePaths`、`TestDeployComponentValidateInputsPassesReleaseLineSettings/backend`：`backend-cd.yml` 還沒有傳入 `apps/backend/.dockerignore`。
    - 新增的 `TestContentVerifyFailsWhenDockerignoreChanged` 在修改前就通過：行為測試的 Python 部署內容是測試自己定義的清單，呼叫端有沒有傳 `.dockerignore` 由上面兩個測試把關。
- [x] 4.2 [after: 4.1] 修改 build job 的 `Warn if deployed content changed since the release tag`，照 design 的判斷順序：沒有路徑、內容相同、tag 較新（`git merge-base --is-ancestor HEAD "refs/tags/${TAG}"`）、tag 較舊而且列得出檔案、其他。每個會失敗的指令都只寫在 `if` 的條件裡，步驟一律以 0 結束，正體中文註解說明為什麼 tag 較新時不提醒。
  - **驗證**：4.1 中這個步驟的行為測試、既有的略過步驟測試與「沒有 `exit 1`、`continue-on-error`」的看守通過。
  - 執行紀錄（2026-12-13）：判斷順序改為沒有路徑、內容相同、tag 較新（`git merge-base --is-ancestor HEAD "refs/tags/${TAG}"`，只輸出一般文字）、tag 較舊而列得出檔案（原本的 warning）、其他（「無法比對」的 warning，訊息補上「tag 不在這次 commit 的歷史上，或比對指令失敗」）。devcontainer 的 `infra/contract` 執行 `go test -race -count=1 -run "TestContentWarn|TestSkip|Warn" ./workflows` 通過，包含 4.1 新增的 `TestContentWarnStaysQuietWhenTagIsOnNewerCommit`、`TestContentWarnReportsUndeterminableWhenTagDiverges` 與「沒有 `exit 1`、`continue-on-error`」的看守。
- [x] 4.3 [after: 4.2] 在 release job 的 `Generate release notes` 與 `Create release` 之間新增 `Verify deployed content still matches main before release`，deploy job 新增輸出 `deploy_content_paths`：
  - 腳本重新取得 `origin/main` 後比對；不同時輸出一行 `::error::`（正式環境已是這次 commit 的內容、`main` 最新 commit 的 CD run 會部署這個版號並建立 tag、若那個 run 被取消或失敗就重跑它、不要重跑這個 run），再逐行列出檔案，以 1 結束；沒有路徑或比對失敗也以 1 結束。
  - 只用 bash 3.2 也有的語法，正體中文註解說明為什麼放在 `Create release` 的前一步。
  - `backend-cd.yml` 的 `image_source_paths` 加入 `apps/backend/.dockerignore`，旁邊的註解說明它本身也決定映像內容。
  - **驗證**：4.1 的測試全部通過；在本機 macOS 以 `/bin/bash`（3.2）於臨時 git repo 實際執行這個步驟的腳本，內容相同與不同兩種情況的結束碼與輸出記在這個任務底下。
  - 執行紀錄（2026-12-13）：release job 在 `Generate release notes` 與 `Create release` 之間新增 `Verify deployed content still matches main before release`，deploy job 新增輸出 `deploy_content_paths`（轉交 `needs.build.outputs.deploy_content_paths`），`release` 的 `needs` 仍只有 `deploy`；檔頭的部署內容說明補上 release job 的比對與 tag 較新時不提醒。`backend-cd.yml` 的 `image_source_paths` 加入 `apps/backend/.dockerignore`。devcontainer 的 `infra/contract` 執行 `gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 6 個套件全部 ok（4.1 的 11 個失敗測試都通過），actionlint 1.7.12 結束碼 0。
    - 本機 macOS 以 `/bin/bash`（GNU bash 3.2.57）於臨時 git repo 執行從 workflow 取出的這個步驟的 `run` 腳本（部署內容是 Go 線的 `apps/backend-go` 加三個排除）：HEAD 和 `origin/main` 相同時結束碼 0，輸出「部署內容和 main 目前的內容相同，接著建立 tag 與 Release」；`main` 多了只改 `apps/backend-go/article_test.go` 的 commit 時結束碼 0；`main` 多了改 `apps/backend-go/article.go` 的 commit 時結束碼 1，輸出一行 `::error::`，接著列出 `apps/backend-go/article.go`；`DEPLOY_CONTENT_PATHS` 為空時結束碼 1。
- [x] 4.4 [after: 4.3] 更新文件：
  - `infra/README.md` 的 Backend CD「失敗時」：新增 release job 比對失敗的處理（正式環境已是這次的內容、確認 `main` 最新 commit 的 run 有部署並建立 tag、不要重跑）；既有「更新成功但 `release` 失敗時選 Re-run failed jobs 補完」那項註明這個比對失敗不適用；略過時 warning 那項補上「tag 建在比這次 commit 新的 commit 上時只輸出一般文字」。
  - Backend CD 的 `image_source_paths` 說明加上 `apps/backend/.dockerignore`。
  - 寫明殘留的時間窗：B 在 A 建立 tag 前的最後一次比對之後才合併時，B 的 run 會略過並以 warning 列出檔案，這時要再 bump 版號，不要重跑 B。
  - 根目錄 `CLAUDE.md` 同一個版號的規則補上「最晚在建立 tag 之前」比對，以及上面這個時間窗要再 bump。
  - **驗證**：`grep -n "部署內容" infra/README.md CLAUDE.md` 列出的段落逐一對照 design 的 Behavior 表，結果記在這個任務底下。
  - 執行紀錄（2026-12-13）：`infra/README.md` 的 Backend CD「失敗時」：「部署內容和 `main` 不同時失敗」改為列出三個失敗的地方（build、deploy 取得憑證前、release 建立 tag 前），release 失敗時說明正式環境已是 A 的內容、不要重跑，並寫明殘留的時間窗（B 的 run 略過並以 warning 列出檔案，要再 bump，不要重跑 B）；「更新成功但 `release` 失敗時選 Re-run failed jobs」補上這個比對失敗不適用；略過時 warning 那項補上 tag 較新時只輸出一般文字、分岔或找不到 tag 時輸出「無法比對」；`image_source_paths` 那項加上 `apps/backend/.dockerignore` 與理由。根目錄 `CLAUDE.md` 補上「最晚在建立 tag 之前」與時間窗要再 bump。`grep -n "部署內容" infra/README.md CLAUDE.md` 列出 8 處，逐一對照 design 的 Behavior 表（含新增的 release 失敗、tag 較新、分岔三列）都一致；Backend Go CD 與 Platform CD 兩項指向「Backend CD」的「失敗時」，不用另外修改。
- [x] 4.5 [after: 4.4] 完整檢查：devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./...`、`gofmt -l .`、`go vet ./...`；actionlint 1.7.12 檢查 `.github/workflows/`；在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，新的兩個情境與兩個範例都有測試。
  - **驗證**：三項結果記在這個任務底下；全部通過才進行 3.1。
  - 執行紀錄（2026-12-13）：devcontainer 的 `infra/contract` 執行 `gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 6 個套件全部 ok；actionlint 1.7.12 檢查 `.github/workflows/` 結束碼 0。在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，結果 `annotated: 39, excluded: 1, missing: 0`：新的情境「Do not create the release when main changed during the deployment」「Stay quiet when the release tag is on a newer commit」與範例「A Go fix merged during the stack update」「An older commit skipped after backend-v2.1.8 was created on a newer commit」「A .dockerignore fix merged before the backend release」都有測試；排除的仍是 2.5 記錄的那個平台範例。

## 5. PR #131 第二輪 LKAIKit 審查修正

第二輪 LKAIKit 審查指出：release job 的比對沒有先確認版號，部署後 `main` 改用新版號時，已部署的版號會永遠沒有 tag（🔴）；文件把 release 比對的所有失敗都寫成不要重跑（🟡）；spec 情境的截止點應是「release 最後一次取得的 `main`」（🟡）。依 design 修改後的「release job 建立 tag 前再比對一次」修正。3.1 移到這組之後。

- [x] 5.1 [after: 4.5] 先寫失敗的測試：
  - **行為測試**（`content_check_behavior_test.go`）：
    - release 步驟：A bump `apps/backend-go/VERSION` 到 `1.0.7`，B bump 到 `1.0.8` 並改 `apps/backend-go/article.go`，HEAD 是 A、`origin/main` 是 B 時以 0 結束，沒有 `::error::`，有一行一般文字寫出 `1.0.8`（情境「Release the deployed version when main moved to a newer version」與範例「A Go version bump merged during the stack update」）。
    - release 步驟既有的測試改為也傳入 `VERSION`、`VERSION_FILE`、`VERSION_FORMAT`；版號相同時的結果不變。
    - release 步驟：`origin/main` 的版號檔讀不到版號時以 1 結束，只有一行 `::error::`。
    - 略過步驟：tag `backend-go-v1.0.7` 建在 A，B 沿用 `1.0.7` 改 `apps/backend-go/article.go`，HEAD 是 B 時輸出 warning，寫出 `backend-go-v1.0.7` 並列出 `apps/backend-go/article.go`（範例「A fix merged after the last check before the release tag」）。
  - **靜態看守**：release 步驟的 env 是 `DEPLOY_CONTENT_PATHS`、`VERSION`（`${{ needs.deploy.outputs.version }}`）、`VERSION_FILE`、`VERSION_FORMAT`（`${{ inputs.version_file }}`、`${{ inputs.version_format }}`）；`read_version` 的逐字相同看守納入 release 步驟（變成四份）。
  - **驗證**：workflow 修改前，devcontainer 的 `go test -race -count=1 ./workflows` 中新測試失敗，這是預期的，失敗的測試記在這個任務底下。
  - 執行紀錄（2026-12-13，workflow 修改前，devcontainer 的 `infra/contract`）：`gofmt -l .` 沒有輸出，`go vet ./workflows` 通過；`go test -race -count=1 ./workflows` 有 11 個測試失敗，原因都符合預期，其他測試通過：
    - release 步驟的 7 個行為測試（`TestContentReleaseVerifyPassesWhenContentMatchesMain`、`...FailsWhenMainChangedDuringDeployment`、`...PassesWhenMainMovedToNewerVersion`、`...FetchesMainItself`、`...IgnoresFilesOutsideDeployedContent`、`...FailsWhenMainVersionIsUnreadable`、`...FailsWhenComparisonFails`）：測試傳入的 4 個 env 鍵和 workflow 宣告的（只有 `DEPLOY_CONTENT_PATHS`）不一致。
    - `TestDeployComponentWorkflowReleaseContentCheckPlacement`（env 不是 4 個鍵）、`TestDeployComponentWorkflowReleaseContentCheckReadsMainVersionOnce`（沒有呼叫 `read_version`）、`TestDeployComponentWorkflowReadVersionIsIdentical` 與 `TestBackendCDDeploySedReadsPyprojectVersion`（release 步驟還沒有第四份 `read_version`）。
    - 新範例的 `TestContentWarnListsFixMergedAfterLastCheckBeforeReleaseTag` 在修改前就通過：略過步驟在 tag 較舊時本來就輸出 warning，這個測試補上範例的對應。
- [x] 5.2 [after: 5.1] 修改 release job 的 `Verify deployed content still matches main before release`：取得 `origin/main` 失敗時輸出可重跑的 `::error::`；以 `read_version` 讀 `main` 的版號，不同就輸出一般文字並以 0 結束，相同才比對內容；比對失敗與讀不到版號的 `::error::` 說明排除原因後可選「Re-run failed jobs」。只用 bash 3.2 的語法。
  - **驗證**：5.1 的測試與既有測試全部通過；本機 macOS 以 `/bin/bash` 執行從 workflow 取出的腳本，版號不同（`1.0.7` 對 `1.0.8`）時結束碼 0，結果記在這個任務底下。
  - 執行紀錄（2026-12-13）：release 步驟新增 env `VERSION`、`VERSION_FILE`、`VERSION_FORMAT`，放入和 deploy 的 `Verify version is still declared on main` 逐字相同的 `read_version`；`git fetch` 失敗、讀不到版號、比對失敗的 `::error::` 都說明排除原因後可選「Re-run failed jobs」；`main` 的版號不同時輸出一般文字並以 0 結束。devcontainer 的 `infra/contract`：`gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 6 個套件全部 ok（5.1 的 11 個失敗測試都通過），actionlint 1.7.12 結束碼 0。
    - 本機 macOS 以 `/bin/bash`（3.2.57）於臨時 git repo 執行從 workflow 取出的腳本（Go 線，`VERSION=1.0.7`）：`main` 相同時結束碼 0；`main` 多了沿用 `1.0.7`、改 `apps/backend-go/article.go` 的 commit 時結束碼 1，`::error::` 後列出 `apps/backend-go/article.go`；`main` 再升到 `1.0.8` 時結束碼 0，輸出「main 目前宣告的版號是 1.0.8，不是這次部署的 1.0.7…照常建立 tag 與 Release」。
- [x] 5.3 [after: 5.2] 更新 `infra/README.md` 的 Backend CD「失敗時」：release 比對失敗依原因區分（同版號內容被取代：不要重跑，確認 B 的 run；取不到 `main`、讀不到版號或比對失敗：排除原因後選「Re-run failed jobs」）；`main` 改用新版號時 release 照常建立 tag；「更新成功但 `release` 失敗」那項的例外只限內容被取代的失敗。
  - **驗證**：`grep -n "Verify deployed content still matches main before release" infra/README.md` 列出的段落和 design 的 Behavior 表一致，記在這個任務底下。
  - 執行紀錄（2026-12-13）：`grep` 列出 2 處。「`deploy` 失敗時」那項改為依錯誤訊息區分：內容不同不要重跑；無法取得 `main`、讀不到版號或無法比對時排除原因後選「Re-run failed jobs」。「部署內容和 `main` 不同時失敗」的 release 那項補上「先比對版號，`main` 宣告了不同的版號時照常建立 tag 與 Release」。兩處和 design 的 Behavior 表（同版號內容不同、`main` 改用不同版號、取不到或讀不到）一致。
- [x] 5.4 [after: 5.3] 完整檢查：devcontainer 的 `infra/contract` 執行 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`；actionlint 1.7.12；在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，新情境與兩個新範例都有測試。
  - **驗證**：結果記在這個任務底下；全部通過才進行 3.1。
  - 執行紀錄（2026-12-13）：devcontainer 的 `infra/contract` 執行 `gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 6 個套件全部 ok；actionlint 1.7.12 結束碼 0。在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，結果 `annotated: 42, excluded: 1, missing: 0`：新情境「Release the deployed version when main moved to a newer version」與範例「A Go version bump merged during the stack update」「A fix merged after the last check before the release tag」都有測試；排除的仍是 2.5 記錄的平台範例。

## 6. PR #131 第三輪 LKAIKit 審查修正

第三輪 LKAIKit 審查指出四則，依合併門檻（只修影響部署或維運判斷的問題）處理：只重跑 release 時，「main 已改用新版號」不能證明這次的 commit 是這個版號最後一次部署（🔴，修）；略過步驟把比對失敗誤當成「已包含」（🟡，修）；錯誤訊息與 README 要求 tag 指向 `main` 最新 commit（🟡，修）；版號與內容比對使用不同的 `main` 快照（🟡，記在 design 的 Risks，移到後續 issue）。3.1 移到這組之後。

- [x] 6.1 [after: 5.4] 先寫失敗的測試：
  - **行為測試**（`content_check_behavior_test.go`）：
    - release 步驟所有既有測試加傳 `RUN_ATTEMPT=1`、`DEPLOY_RUN_ATTEMPT=1`，結果不變（同一次執行）。
    - 只重跑 release（`RUN_ATTEMPT=2`、`DEPLOY_RUN_ATTEMPT=1`）：A、B 都宣告 `1.0.7`、B 改 `apps/backend-go/article.go`、C bump 到 `1.0.8`。HEAD 是 A 時以 1 結束，只有一行 `::error::`，並列出 `apps/backend-go/article.go`（情境「Do not release a superseded commit when only the release is re-run」與範例「Re-run an older Go release after the version moved on」）；HEAD 是 B 時以 0 結束。
    - 只重跑 release，A 宣告 `1.0.7`，之後只有 C bump 到 `1.0.8` 並改 `apps/backend-go/article.go`：以 0 結束。
    - 同一次執行（兩個 attempt 都是 1），A、B、C 同上，HEAD 是 A：以 0 結束（情境「Release the deployed version when main moved to a newer version」）。
    - 略過步驟：tag 建在 HEAD、`DEPLOY_CONTENT_PATHS` 含 git 不認得的 pathspec 時以 0 結束，只有一行含「無法比對」的 `::warning::`，沒有「已包含」的一般文字。
  - **靜態看守**（`backend_cd_test.go`）：release 步驟的 env 剛好六個鍵（新增 `RUN_ATTEMPT` = `${{ github.run_attempt }}`、`DEPLOY_RUN_ATTEMPT` = `${{ needs.deploy.outputs.run_attempt }}`）；deploy job 的輸出 `run_attempt` 是 `${{ github.run_attempt }}`；release 步驟呼叫 `read_version` 剛好兩次（讀 `main` 一次、逐一讀之後的 commit 一次）。
  - **驗證**：workflow 修改前，devcontainer 的 `go test -race -count=1 ./workflows` 中新測試失敗，這是預期的，失敗的測試記在這個任務底下。
  - 執行紀錄（2026-12-13，workflow 修改前，devcontainer 的 `infra/contract`）：`gofmt -l .` 沒有輸出，`go vet ./workflows` 通過；`go test -race -count=1 ./workflows` 有 13 個測試失敗，原因都符合預期，其他測試通過：
    - release 步驟的 10 個行為測試（既有 7 個加上新的 `TestContentReleaseVerifyChecksLastSameVersionCommitWhenOnlyReleaseIsRerun`、`...PassesWhenOnlyReleaseIsRerunWithoutLaterFix`、`...PassesInSameAttemptWhenMainMovedPastSameVersionFix`）：測試傳入的 6 個 env 鍵和 workflow 宣告的 4 個不一致。
    - `TestContentWarnReportsUndeterminableWhenComparisonFailsOnTaggedCommit`：tag 在 HEAD、pathspec 無效時，現行略過步驟輸出「backend-v2.1.7 建在比這次 commit 新的 commit 上，已包含…」，不是「無法比對」的 warning。
    - `TestDeployComponentWorkflowReleaseContentCheckPlacement`（env 只有 4 個鍵、deploy job 沒有輸出 `run_attempt`）、`TestDeployComponentWorkflowReleaseContentCheckReadsVersionTwice`（`read_version` 只呼叫 1 次）。
- [x] 6.2 [after: 6.1] 修改 workflow：
  - deploy job 新增輸出 `run_attempt`；release 步驟先解析部署內容的路徑，`main` 的版號不同時依 design 的第 3 步區分同一次執行與只重跑 release；`::error::` 與 build、deploy 比對步驟的訊息改為「`main` 上較新的 commit 的 CD run 會部署這個版號」（build 與 deploy 兩份仍逐字相同）。
  - 略過步驟先存下 `git diff --quiet` 的結束碼，只有 1 才判斷先後。
  - 只用 bash 3.2 的語法。
  - **驗證**：6.1 的測試與既有測試全部通過；本機 macOS 以 `/bin/bash` 執行從 workflow 取出的 release 腳本，6.1 的只重跑 release 兩種情況（HEAD 是 A、HEAD 是 B）的結束碼記在這個任務底下。
  - 執行紀錄（2026-12-13）：deploy job 新增輸出 `run_attempt`；release 步驟新增 env `RUN_ATTEMPT`、`DEPLOY_RUN_ATTEMPT`，先解析部署內容的路徑，`main` 的版號不同時，同一次執行照常建立 tag，只重跑 release 時依序讀 `HEAD..origin/main` 的版號，找出仍宣告這次版號的最後一個 commit 比對部署內容；build、deploy、release 三個比對步驟的訊息與註解改為「`main` 上較新的 commit 的 CD run」（build 與 deploy 兩份仍逐字相同）；略過步驟先存下 `git diff --quiet` 的結束碼，只有 1 才判斷先後，其他非零值輸出「無法比對」。devcontainer 的 `infra/contract`：`gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 6 個套件全部 ok（6.1 的 13 個失敗測試都通過），actionlint 1.7.12 結束碼 0。
    - 本機 macOS 以 `/bin/bash`（3.2.57）執行從 workflow 取出的 release 腳本（A、B 宣告 `1.0.7`、B 改 `apps/backend-go/article.go`、C bump 到 `1.0.8`）：只重跑 release（`RUN_ATTEMPT=2`、`DEPLOY_RUN_ATTEMPT=1`）且 HEAD 是 A 時結束碼 1，`::error::` 後列出 `apps/backend-go/article.go`；HEAD 是 B 時結束碼 0；同一次執行（兩個都是 1）且 HEAD 是 A 時結束碼 0。
- [x] 6.3 [after: 6.2] 更新 `infra/README.md` 的 Backend CD「失敗時」：確認修正已部署的方式改為「這個版號的 tag 與 Release 存在，而且 tag 所在的 commit 包含那個修正（`git merge-base --is-ancestor <修正的 commit> <tag>`）」，重跑時找的是包含那個修正、版號相同的 run，不要求是 `main` 最新的 commit；補上只重跑 release 而 `main` 已改用新版號時的處理。
  - **驗證**：`grep -n "最新 commit" infra/README.md` 不再要求 tag 指向 `main` 最新的 commit，結果記在這個任務底下。
  - 執行紀錄（2026-12-13）：「部署內容和 `main` 不同時失敗」改為確認這個版號的 tag 與 Release 存在、tag 所在的 commit 包含 B（`git merge-base --is-ancestor <B 的 commit> <tag>`），並說明 tag 不一定指向 `main` 最新的 commit；「`deploy` 失敗時」補上只重跑 release 而 `main` 已改用新版號時的處理；Backend Go CD 那項與根目錄 `CLAUDE.md` 改為「同一個版號較新的 commit 的 run」。`grep -n "最新 commit" infra/README.md` 剩 3 處，都是既有的其他說明（呼叫端的 workflow 來自 `main` 的最新 commit、「`main` 宣告的版號還沒有 tag」的 warning 判斷與合併後檢查清單），沒有要求 tag 指向 `main` 最新的 commit。
- [x] 6.4 [after: 6.3] 完整檢查：devcontainer 的 `infra/contract` 執行 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`；actionlint 1.7.12；在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，新情境與範例有測試。開後續 issue 記錄「每個關卡只 fetch 一次」。
  - **驗證**：結果與 issue 編號記在這個任務底下；全部通過才進行 3.1。
  - 執行紀錄（2026-12-13）：devcontainer 的 `infra/contract` 執行 `gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 6 個套件全部 ok；actionlint 1.7.12 結束碼 0。後續 issue：#132（部署前的版號與內容比對改用同一個 main 快照）。在 worktree 根目錄執行 `spectra coverage block-stale-same-version-release --json`，結果 `annotated: 44, excluded: 1, missing: 0`：新情境「Do not release a superseded commit when only the release is re-run」與範例「Re-run an older Go release after the version moved on」都有測試；排除的仍是 2.5 記錄的平台範例。
  - 第四輪 LKAIKit 審查（2026-12-13）的兩則依合併門檻移到 #133：🔴「只重跑 release 時，最後一個同版號 commit 的內容不代表最後部署的內容」（同版號多次部署、release 都失敗、還原 commit 的 CD 被取消時才會發生，#80 之前只重跑 release 一律建立 tag，問題更大，徹底解決需要部署紀錄機制）；🟡「歷史掃描應沿第一父系」（`main` 的分支保護要求線性歷史，合併提交進不來）。design 的 Risks 與 `infra/README.md` 已補上這個已知限制。

## 7. PR #131 第五輪 LKAIKit 審查處理

審查跑到第五輪時，問題都集中在「只重跑 release 補救」這條路徑。2026-12-13 擁有者決定到此為止：這一輪只修文件，其餘移到 #133；之後的審查只修這次變更造成的部署問題。

- [x] 7.1 [after: 6.4] 更新文件：
  - 根目錄 `CLAUDE.md` 的同版號規則註明只適用 backend、backend-go、platform 三條發版線。
  - `infra/README.md` 補上人工補發 tag 與 Release 的流程，涵蓋兩種情況：步驟拒絕建立 tag，但確認這次的 commit 是這個版號最後成功更新 stack 的 run；tag 已推送、Release 沒有建立。
  - 第五輪的 🔴「tag 已推送但 Release 失敗時補不回」與 🟡「歷史掃描可能保守地拒絕」移到 #133，在 #133 留言記錄。
  - **驗證**：`grep -n "人工補發" infra/README.md` 與 `grep -n "只適用 backend" CLAUDE.md` 各列出一處，#133 的留言連結記在這個任務底下。
  - 執行紀錄（2026-12-13）：`infra/README.md` 的「`deploy` 失敗時」那項補上「人工補發 tag 與 Release」（步驟拒絕時在 Actions 確認後以 `git tag`、`git push` 與 `gh release create <tag> --title "<元件> v<版號>" --generate-notes` 補發；tag 已存在只補 Release，不移動 tag）；`CLAUDE.md` 的同版號規則註明只適用三條發版線、web 的 CD 沒有這些比對。`grep -n "人工補發" infra/README.md` 與 `grep -n "只適用 backend" CLAUDE.md` 各列出一處。兩則審查意見移到 #133：https://github.com/leoho0722/naver-blog-image-downloader/issues/133#issuecomment-7670974646。
- [x] 7.2 [after: 7.1] 處理第六輪審查：
  - 修正 `infra/README.md` 這次寫錯的地方：人工補發的條件改為「之後版號相同的 run 都沒有改動任何正式 stack」（Platform CD 依序更新兩個 stack，第二個失敗回滾不會還原第一個）；「平台線沒有映像」那句移回映像 artifact 保存期限的說明。
  - 🔴「只重跑 release 時，`main` 的內容相同不代表正式環境是這次部署的內容」：#80 之前就存在（只重跑 release 一律建立 tag），補在 #133。
  - 🟡「Python 映像的部署內容漏了 `Dockerfile.dockerignore`」：新比對的缺口，不是這次造成的退步，移到 #134。
  - **驗證**：`grep -n "沒有改動任何正式 stack" infra/README.md` 與 `grep -n "不受映像 artifact 保存期限的限制" infra/README.md` 各列出一處；#133 的留言與 #134 記在這個任務底下。
  - 執行紀錄（2026-12-13）：兩個 grep 各列出一處（都在「Backend CD」的「`deploy` 失敗時」那項）。#133 的留言：https://github.com/leoho0722/naver-blog-image-downloader/issues/133#issuecomment-7671024312；後續 issue：#134（Python 映像的部署內容補上 Dockerfile.dockerignore）。
- [x] 7.3 [after: 7.2] 處理第七輪審查：
  - 🔴「人工補發前必須排除仍可能部署的同版號 run」：`infra/README.md` 拿掉自行補 tag 的步驟，改為「步驟拒絕建立 tag 時」先等這條發版線排隊中或執行中的 CD run 與 `main` 上還沒跑完的 CI 結束，仍沒有 tag 就 bump 版號重新部署；只保留「tag 已推送、Release 沒有建立」時以 `gh release create` 補建 Release、不移動 tag。
  - 🟡「Python 映像比對漏掉 `Dockerfile.dockerignore`」：已追蹤在 #134。
  - 🟡「歷史版號讀取失敗會被當成已換版」：#80 之前只重跑 release 一律建立 tag，不是這次造成的退步；#133 已列出「歷史中讀不到版號時回報無法確認」。
  - **驗證**：`grep -c "git tag <tag> <commit>" infra/README.md` 是 0，`grep -n "步驟拒絕建立 tag 時" infra/README.md` 列出一處。
  - 執行紀錄（2026-12-13）：`grep -c "git tag <tag> <commit>" infra/README.md` 是 0；`grep -n "步驟拒絕建立 tag 時" infra/README.md` 列出一處（「Backend CD」的「`deploy` 失敗時」那項）；`CLAUDE.md`、workflow、design 與 delta spec 都沒有提到人工補發 tag。
- [x] 7.4 [after: 7.3] 處理第八輪審查（整體結論 🟡，沒有阻擋合併的問題）：
  - `infra/README.md` 補建 Release 的指令加上 `--verify-tag`：遠端沒有這個 tag 時直接失敗，不會從預設分支建立新的 tag。
  - `infra/contract/workflows/image_inputs_behavior_test.go` 的 `writeValidateInputsFiles` 寫檔前以 `filepath.IsLocal` 確認路徑留在暫存目錄底下，不通過就讓測試失敗。
  - **驗證**：`grep -c "\-\-verify-tag" infra/README.md` 是 1；devcontainer 的 `infra/contract` 執行 `gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 全部 ok。
  - 執行紀錄（2026-12-13）：`grep -c "\-\-verify-tag" infra/README.md` 是 1；`gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 6 個套件全部 ok。
