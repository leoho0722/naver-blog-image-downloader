## Context

- `.github/workflows/deploy-component.yml` 是 Backend CD、Backend Go CD、Platform CD 共用的部署 workflow，有 `build`、`deploy`、`release` 三個 job。三條線都傳 `on_tag_exists: skip`，每條線的 run 以 `concurrency`（`cancel-in-progress: false`）整個 run 依序執行。
- build job 目前的步驟依序是：
  1. `Checkout code`
  2. `Verify commit is on main`（取得 `origin/main`，確認這次的 commit 是它的祖先）
  3. `Validate inputs`（驗證 `stacks` 等輸入）
  4. `Extract version and check release tag`
  5. 略過時才執行：`Report skipped release`、`Warn if main's version is unreleased`
  6. 有映像時：建置映像
- `Extract version and check release tag` 的判斷：
  - tag 已存在就略過（`skip=true`），不比對 `main`。
  - tag 不存在就要求版號等於 `origin/main` 宣告的版號，不等就失敗。
- deploy job 在取得 AWS 憑證前，以 `Verify version is still declared on main` 再比對一次版號。
- 看守測試把版號步驟的寫法固定住（`04-add-platform-release-line` 的決策「略過時 main 的版號還沒有 tag 就輸出 warning」）：
  - 略過時不讀 `main`。
  - 剛好呼叫兩次 `read_version`。
  - 沒有放行的寫法。
- `infra/contract/workflows` 已有行為測試（`skip_steps_behavior_test.go`）：從 workflow 取出步驟的 `run` 腳本，在 `t.TempDir()` 的臨時 git repo 裡以 GitHub 相同的 bash 參數實際執行，檢查結束碼與 workflow 命令（`::warning::` 等）。新步驟沿用這套工具。
- 映像的來源：
  - Python：`apps/backend/.dockerignore` 只放行 `Dockerfile`、`pyproject.toml`、`uv.lock`、`src/`。
  - Go：Dockerfile 以 `COPY . .` 複製整個 `apps/backend-go` 後 `go build`，但測試檔（`*_test.go`）、`testdata/` 與文件不會進到執行檔。
- 相關的既有決策（都仍有效，這個 change 不推翻）：
  - `03-unify-version-rule`「Backend CD 版號已發布時略過並列出未部署的變更」：略過時成功結束，理由是「失敗的結果在 main 上顯示紅色，卻沒有任何東西需要修」。
  - `04-add-platform-release-line`「略過時 main 的版號還沒有 tag 就輸出 warning」：提醒放在獨立步驟，一定以 0 結束，不放進版號步驟。
  - `split-packaging-service`「模板加入打包服務但不升後端版號」：刻意先合併模板、不升版號，由下一個 PR 一起部署。
  - `04-add-platform-release-line` 的「後續事項」：同版號發版的競爭另開 change，就是這個 change。

## Goals / Non-Goals

**Goals:**

- 同一個版號底下，正式環境部署的一定是 `main` 上最新的部署內容；較舊的內容不會部署，也不會拿到 tag。
- 版號已發布之後，部署內容又有變更時，略過的 run 留下維運者看得到的 warning。
- 三條線一起生效，不分別實作。

**Non-Goals:**

- 不改既有的版號比對、略過說明與「main 的版號還沒有 tag」的 warning。
- 不讓略過的 run 失敗。
- 不改 Deploy Test。
- 不抽出共用的發版流程（#63）。
- 不升任何元件的版號。

## Decisions

### 部署內容由 stacks 與新輸入 image_source_paths 組成

部署內容是一組 git pathspec：

- `stacks` 每一行的模板與參數檔（依 `stacks` 的順序），由 `Validate inputs` 從已驗證的 `stacks` 取得，呼叫端不必重複填寫。
- 新輸入 `image_source_paths`：建置映像用到的來源，每行一個。

`image_source_paths` 的規則（在 `Validate inputs` 驗證，不符就在建置前失敗）：

- 有映像（`dockerfile_path`、`build_context`、`ecr_repository` 三個都填）時必填，沒有映像時必須留空。
- 每一行是 `build_context` 本身或它底下的路徑，可以加上 `:(exclude)` 前綴表示排除。路徑只能含英數字、`.`、`_`、`-`、`/` 與 `*`，不能含 `..`。
- 至少一行沒有 `:(exclude)`。

`Validate inputs` 加上 `id`，以多行輸出 `deploy_content_paths` 交給後面的步驟與 deploy job（job 輸出）。

三條線傳入的值：

| 發版線 | `image_source_paths` | 部署內容合計 |
| --- | --- | --- |
| Backend CD | `apps/backend/Dockerfile`、`apps/backend/pyproject.toml`、`apps/backend/uv.lock`、`apps/backend/src` | 加上 `infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json` |
| Backend Go CD | `apps/backend-go`、`:(exclude)apps/backend-go/*_test.go`、`:(exclude)apps/backend-go/testdata`、`:(exclude)apps/backend-go/*.md` | 加上 `infra/ai-parser.yaml`、`infra/params/prod-ai-parser.json` |
| Platform CD | 不傳（沒有映像） | `infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`、`infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json` |

版號檔也落在部署內容裡（Python 的 `pyproject.toml`、`uv.lock`，Go 的 `VERSION`），但兩個 commit 版號相同才會進行比對，所以不影響結果。

考慮過的做法：

- 直接用 `skip_notice_paths` 當部署內容。不採用：它列的是整個 `apps/backend`、`apps/backend-go`，只改測試或文件也會被當成內容不同，部署前的比對會誤擋，略過時也會誤報。
- 比對建好的映像 digest。不採用：映像建置不是逐位元組可重現的，同樣的來源也會得到不同的 digest。

### 要部署時，部署內容必須等於 origin/main

build job 在 `Extract version and check release tag` 之後、建置映像之前，新增步驟 `Verify deployed content matches main`，條件是 `steps.version.outputs.skip == 'false'`：

1. 重新取得 `origin/main`：`git fetch --no-tags origin '+refs/heads/main:refs/remotes/origin/main'`。
2. 以 `git diff --quiet origin/main HEAD -- <部署內容>` 比對。
3. 結果：
   - 相同：輸出一行一般文字說明相同，以 0 結束。
   - 不同：輸出一行 `::error::`，說明 `main` 上同一個版號已有較新的部署內容，這次不推送映像、不更新 stack、不建立 tag；`main` 最新 commit 的 CD run 會部署這個版號，若那個 run 被取消或失敗，到 Actions 頁面重跑它。接著以一般文字逐行列出 `git diff --name-only` 的檔案，然後以 1 結束。
   - 比對指令本身失敗（結束碼不是 0 或 1）：輸出 `::error::` 說明無法比對，以 1 結束。

`Verify commit is on main` 已確認這次的 commit 是 `origin/main` 的祖先，所以內容不同只可能是 `main` 上之後的 commit 改了部署內容。

deploy job 在 `Verify version is still declared on main` 之後、`Check account ID secret` 之前，新增 `Verify deployed content still matches main`，`run` 腳本和 build job 的新步驟逐字相同（看守測試確認），部署內容取自 build job 的輸出。這樣可以縮小 build 到部署之間 `main` 又前進的時間窗，比照既有的版號複查。

失敗而不是略過：A 的內容已經落後，A 這個 run 已經沒有正確的事可做。這和既有「較舊版號的 commit 失敗」的做法一致（`Extract version and check release tag` 的版號比對）。B 的 run 會在 A 之後執行並部署；B 的 CI 沒有觸發 CD 時，A 的紅色結果是唯一的提醒。

考慮過的做法：

- 不同時略過（綠色）並輸出 warning。不採用：B 的 run 沒有出現時，版號就一直沒有部署，只剩綠色 run 的註記。
- 把比對放進 `Extract version and check release tag`。不採用：那個步驟的寫法由看守測試固定，兩種檢查混在同一段腳本，之後修改的人要同時顧兩套規則（同 `04-add-platform-release-line` 的理由）。

### 略過時，部署內容和已發布的不同就輸出 warning

build job 在 `Warn if main's version is unreleased` 之後，新增步驟 `Warn if deployed content changed since the release tag`，條件是 `steps.version.outputs.skip == 'true'`：

- 以 `git diff --quiet "refs/tags/<tag>" HEAD -- <部署內容>` 比對。tag 已由版號步驟的 `git fetch --tags --force` 取得。
- 結果：
  - 相同：輸出一行一般文字說明相同。
  - 不同：輸出一行 `::warning::`，寫出 tag 名稱與不同的檔案數，說明這些變更要再 bump 版號才會部署；接著以一般文字逐行列出檔案。
  - 比對指令失敗：輸出 `::warning::` 說明無法比對。
- 這個步驟一定以 0 結束：會失敗的指令只寫在 `if` 的條件裡，沒有 `exit 1`，也不設 `continue-on-error`，寫法比照 `Warn if main's version is unreleased`。

這個 warning 也會出現在「刻意先合併模板、之後再 bump」的情況（`split-packaging-service`）。那時的內容也確實還沒部署，warning 的說明正確，只是提醒，不會讓 run 失敗。

### 文件補上同版號的規則

在 `infra/README.md` 的 Backend CD 失敗說明清單與根目錄 `CLAUDE.md` 的「版號管理與發布流程」補上兩件事：

- **版號還沒有 tag 時**：沿用同一個版號修正（例如 A 的 CD 還在跑時合併 B），A 的 run 會在部署內容比對失敗，由 B 的 run 部署並建立 tag；看到 A 的失敗時確認 B 的 run 有部署即可。
- **版號已有 tag 時**：任何部署內容的修正都要再 bump 版號才會部署。略過的 run 會以 warning 列出還沒部署的檔案。

## Implementation Contract

**Behavior**：

| 情況 | 結果 |
| --- | --- |
| 版號沒有 tag、等於 `main` 的版號，部署內容等於 `origin/main` | 照舊建置、部署、建立 tag |
| 版號沒有 tag、等於 `main` 的版號，部署內容和 `origin/main` 不同 | build job 的新步驟失敗，不建置映像、不推送、不更新 stack、不建立 tag；`::error::` 加上不同的檔案清單 |
| build 通過後 `main` 又前進，部署內容變得不同 | deploy job 的新步驟在取得 AWS 憑證前失敗，不推送、不更新 stack、不建立 tag |
| 版號已有 tag，部署內容和 tag 所在 commit 不同 | 略過（成功），既有 notice 照舊，另外輸出一行 `::warning::` 加上檔案清單 |
| 版號已有 tag，部署內容和 tag 所在 commit 相同（例如只改測試、文件或合約測試） | 略過（成功），沒有新的 warning |
| 版號沒有 tag 且不等於 `main` 的版號 | 照舊在版號步驟失敗，新步驟不執行 |

**Interface**：

- `deploy-component.yml` 新增輸入 `image_source_paths`（`type: string`、`required: false`、`default: ""`）。
- `Validate inputs` 加上 `id: inputs`，輸出 `deploy_content_paths`。build job 新增輸出 `deploy_content_paths`，deploy job 以 `needs.build.outputs.deploy_content_paths` 讀取。
- 新步驟的名稱：
  - `Verify deployed content matches main`（build job）
  - `Verify deployed content still matches main`（deploy job）
  - `Warn if deployed content changed since the release tag`（build job）
- `backend-cd.yml`、`backend-go-cd.yml` 傳入上表的 `image_source_paths`；`platform-cd.yml` 不變。

**Acceptance criteria**：

- **行為測試**：新檔 `infra/contract/workflows/content_check_behavior_test.go` 沿用 `skip_steps_behavior_test.go` 的工具（臨時 repo、步驟取出、執行與輸出檢查），在臨時 git repo 中實際執行三個新步驟的腳本，涵蓋 delta spec 的每個情境與範例。
- **靜態看守**：
  - 三個新步驟的條件與位置。
  - build 與 deploy 的比對腳本逐字相同。
  - 略過時的新步驟沒有 `exit 1` 與 `continue-on-error`。
  - `Validate inputs` 對 `image_source_paths` 的驗證：有映像時缺少、沒有映像時有值、路徑不在 `build_context` 底下、含 `..`、只有排除行，都要失敗。這項以實際執行腳本的方式驗證，比照 `image_inputs_behavior_test.go`。
  - 三條線傳入的 `image_source_paths` 等於上表。
- **既有測試**：鎖住 `deploy-component.yml` 輸入清單或步驟順序的既有測試，例如 `backend_cd_test.go`、`platform_cd_test.go`，依新的輸入與步驟更新，不放寬其他斷言。
- **CI**：`infra/contract` 的 `go test -race -count=1 ./...` 與 Infra CI 的 actionlint 通過。

**Scope**：

- 範圍內：
  - `deploy-component.yml`、`backend-cd.yml`、`backend-go-cd.yml`
  - `infra/contract/workflows` 的測試
  - `infra/README.md`、`CLAUDE.md`
- 範圍外：
  - 版號步驟本身與兩個既有的略過步驟
  - `deploy-test.yml`
  - 三個元件的原始碼與版號
  - #63 的共用流程重構

## Risks / Trade-offs

- [A 失敗的紅色 run 在 B 部署後成為雜訊] → `::error::` 的說明直接寫出「確認 `main` 最新 commit 的 CD run 有部署這個版號」，文件也寫出處理方式；這種競爭很少發生。
- [`image_source_paths` 和 Dockerfile 實際複製的來源不一致] → 看守測試固定三條線的值；Python 的值和 `.dockerignore` 放行的相同。日後改 Dockerfile 或 `.dockerignore` 時要一起改，在 `deploy-component.yml` 的輸入說明與 `infra/README.md` 寫明。
- [比對漏掉真正影響部署的檔案] → 漏掉時只會退回目前的行為（版號比對），不會比現在更糟。
- [這個 change 合併的當下，三條線剛好有沒有 tag 的版號在部署] → 合併前確認三條線的版號都已有 tag（`backend-v`、`backend-go-v`、`platform-v` 各自等於 `main` 宣告的版號）。
- [改到 #63 也會改的檔案] → #63 在這個 change 合併後再開始。

## Migration Plan

1. 合併前確認三條線 `main` 宣告的版號都已有 tag。
2. 合併後，下一次三條線的 CD run 會執行新步驟：
   - 有 bump 的 run：新步驟輸出「部署內容和 main 相同」，照常部署。
   - 沒有 bump 的 run：新步驟輸出「部署內容和 tag 相同」，或輸出 warning 列出還沒部署的檔案。
3. 回復：還原這個 change 的合併 commit。workflow 回到只比對版號，不影響已部署的資源。
