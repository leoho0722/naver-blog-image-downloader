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
| Backend CD | `apps/backend/Dockerfile`、`apps/backend/.dockerignore`、`apps/backend/pyproject.toml`、`apps/backend/uv.lock`、`apps/backend/src` | 加上 `infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json` |
| Backend Go CD | `apps/backend-go`、`:(exclude)apps/backend-go/*_test.go`、`:(exclude)apps/backend-go/testdata`、`:(exclude)apps/backend-go/*.md` | 加上 `infra/ai-parser.yaml`、`infra/params/prod-ai-parser.json` |
| Platform CD | 不傳（沒有映像） | `infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`、`infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json` |

Python 的 `.dockerignore` 決定 `src` 底下哪些檔案進入 build context，只改它也會改變映像內容，所以它本身也是部署內容（PR #131 的 LKAIKit 審查補上）。Go 沒有 `.dockerignore`，Dockerfile 以 `COPY . .` 複製整個資料夾；日後新增 `apps/backend-go/.dockerignore` 時，它落在 `apps/backend-go` 底下，不在排除清單內，會自動算進部署內容。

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

### 略過時先確認 tag 所在 commit 比較舊，才輸出 warning

PR #131 的審查指出，上一個決策只比對內容、沒有比對先後，會誤報：A 把版號 bump 成 `2.1.8`，沿用 `2.1.8` 的修正 B 的 CI 比較快跑完，B 的 run 先部署並把 `backend-v2.1.8` 建在 B。A 的 run 之後看到 tag 就略過，拿 A 和 B 比對，列出 B 已經部署的檔案，說它們「還沒部署、要再 bump」。維運者照做就會多 bump 一次。

`Warn if deployed content changed since the release tag` 依序判斷（每個會失敗的指令都只寫在 `if` 的條件裡，步驟一定以 0 結束）：

1. 沒有部署內容的路徑：輸出「無法確認」的 `::warning::`（不變）。
2. `git diff --quiet "refs/tags/<tag>" HEAD -- <部署內容>` 的結束碼先存下來：0 是相同，輸出一行一般文字（不變）；不是 0 或 1（比對指令本身失敗）直接走到第 5 步，不判斷先後（PR #131 第三輪 LKAIKit 審查指出，否則比對失敗也可能被當成「已包含」）；1 才進入第 3、4 步。
3. `git merge-base --is-ancestor HEAD "refs/tags/<tag>"` 成立（tag 建在比這次 commit 新的 commit 上）：輸出一行一般文字，說明 tag 已經包含這次 commit 的內容、沒有還沒部署的變更，不輸出 warning。
4. `git merge-base --is-ancestor "refs/tags/<tag>" HEAD` 成立，而且 `git diff --name-only` 列出檔案（tag 比較舊）：輸出原本的 `::warning::` 與檔案清單。
5. 其他（兩個 commit 分岔、找不到 tag、比對指令失敗）：輸出「無法比對」的 `::warning::`。

build job 的 checkout 是完整歷史（`fetch-depth: 0`），tag 已由版號步驟取得，`git merge-base` 不需要再 fetch。第 2 步排在第 3 步之前：tag 就在這次的 commit 上時，兩個方向的祖先判斷都成立，但內容一定相同，在第 2 步就結束。

考慮過的做法：

- 改成比對 `origin/main` 而不是 tag。不採用：要回答的是「這個 commit 的內容有沒有部署」，tag 才是已部署內容的紀錄；`main` 之後的 commit 由各自的 run 提醒。

### release job 建立 tag 前再比對一次

審查也指出，deploy job 的比對在取得 AWS 憑證之前，之後還有推送映像、更新 stack（可能要數分鐘）與 release job（`lkai` 撰寫 Release Notes，也要數分鐘），中間都沒有再檢查。A 通過比對後、建立 tag 之前合併了沿用同一個版號、改了部署內容的 B，A 的 release job 照樣把 tag 建在 A；B 的 run 在 concurrency group 裡等到 A 整個 run 結束才開始，看到 tag 就略過，正式環境停在 A 的舊內容。這正是這個 change 要防止的情況。

release job 在 `Generate release notes` 之後、`Create release` 之前新增步驟 `Verify deployed content still matches main before release`：

1. 重新取得 `origin/main`（寫法同 build 與 deploy 的比對步驟）。取不到時輸出 `::error::`，說明排除原因後在這個 run 頁面選「Re-run failed jobs」重新比對，以 1 結束。
2. 以 `read_version` 讀出 `origin/main` 宣告的版號（和 build、deploy 的三份逐字相同，看守測試確認四份一致）。讀不到或不是三段版號時，輸出同樣可重跑的 `::error::`，以 1 結束。
3. `main` 宣告的版號和這次部署的版號（`needs.deploy.outputs.version`）不同：
   - release 和 deploy 在同一次執行（deploy job 的新輸出 `run_attempt` 等於 release 的 `github.run_attempt`）：輸出一行一般文字，說明 `main` 已改用較新的版號、這次部署的版號照常建立 tag 與 Release，以 0 結束。同一條線的 run 在 concurrency group 裡依序執行，這次的部署到 release 之間不會有別的 run 更新 stack，這次就是這個版號最後一次部署；這時若讓 release 失敗，這個版號就永遠沒有 tag（PR #131 第二輪 LKAIKit 審查指出）。
   - 只重跑了 release（兩個 attempt 不同）：上一次部署之後，同一個版號可能已由較新的 commit 部署過（PR #131 第三輪 LKAIKit 審查指出）。依序讀 `HEAD..origin/main` 每個 commit 的版號，找出仍宣告這次版號的最後一個 commit（沒有就是 HEAD），比對它和 HEAD 的部署內容：相同就照常建立 tag；不同就輸出 `::error::`，說明 `main` 上之後同一個版號的 commit 改了部署內容、這個版號最後部署的可能不是這次的 commit，請到 Actions 頁面確認最後成功更新 stack 的 run 並重跑那個 run 的 release，接著列出檔案，以 1 結束；讀不到 commit 清單或比對失敗時輸出可重跑的 `::error::`。無法確認時不自動建立 tag。
4. 版號相同：以 `git diff --quiet origin/main HEAD -- <部署內容>` 比對，部署內容取自 deploy job 的新輸出 `deploy_content_paths`（deploy job 轉交 build job 的輸出，`release` 仍只 `needs: deploy`）。
   - 相同：輸出一行一般文字，以 0 結束，接著建立 tag 與 Release。
   - 不同：輸出一行 `::error::`，說明正式環境已經是這次 commit 的內容，但 `main` 上同一個版號已有較新的部署內容，所以不建立 tag 與 Release；`main` 最新 commit 的 CD run 會部署這個版號並建立 tag，若那個 run 被取消或失敗，到 Actions 頁面重跑它；不要重跑這個 run（重跑同樣會失敗）。接著逐行列出不同的檔案，以 1 結束。
   - 沒有部署內容的路徑，或比對指令失敗：輸出 `::error::` 說明無法比對、不建立 tag 與 Release、排除原因後可選「Re-run failed jobs」重新比對，以 1 結束。

只有「同一個版號、內容已被取代」的失敗不要重跑；其他失敗（取不到 `main`、讀不到版號、比對指令失敗）重跑時會重新取得 `main` 再判斷，`main` 仍是這次的內容時就會建立 tag。

放在 `Create release` 的前一步：`Generate release notes` 可能要數分鐘，放在它之後才能把殘留的時間窗縮到最短。release job 在 macOS runner 執行，系統的 bash 是 3.2 版，腳本只用 3.2 也有的語法（陣列與 `+=`、here-string，不用 `mapfile` 與關聯陣列），比照同一個 job 的 `Get commits since last release tag`。錯誤訊息和 build、deploy 的比對步驟不同（stack 已經更新），所以這份腳本不要求和它們逐字相同。

A 的 run 失敗時，正式環境短暫是 A 的內容，B 的 run 接著部署 B 的內容並建立 tag。這和沒有 tag 的 A 部署失敗後由 B 補上的情況相同，不需要回復。

考慮過的做法：

- 在推送映像或更新 stack 之後再比對一次。不採用：真正讓 B 被略過的是 tag，只要 tag 不建在舊的 commit 上，B 的 run 就會部署；在 `Create release` 之前比對涵蓋了 stack 更新與 Release Notes 兩段時間。
- 讓 B 的 run 在 tag 已存在時改成部署。不採用：那要改版號步驟「tag 存在就略過」的既有規則，也會讓重跑舊的 run 重新部署，超出這個 change 的範圍。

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
| 版號已有 tag，tag 所在 commit 比這次的 commit 舊，部署內容不同 | 略過（成功），既有 notice 照舊，另外輸出一行 `::warning::` 加上檔案清單 |
| 版號已有 tag，部署內容和 tag 所在 commit 相同（例如只改測試、文件或合約測試） | 略過（成功），沒有新的 warning |
| stack 更新後、release 最後一次取得的 `main` 有同版號而部署內容不同的 commit | release job 的新步驟失敗，不建立 tag 與 Release；`::error::` 說明正式環境已是這次的內容、由 `main` 最新 commit 的 run 部署、不要重跑，並列出檔案 |
| stack 更新後、release 最後一次取得的 `main` 宣告了不同的版號（同一次執行） | release job 的新步驟成功，照常建立這次版號的 tag 與 Release |
| 只重跑 release，`main` 宣告了不同的版號，之後仍宣告這次版號的 commit 沒有改部署內容 | 新步驟成功，照常建立 tag 與 Release |
| 只重跑 release，`main` 宣告了不同的版號，之後仍宣告這次版號的 commit 改了部署內容 | 新步驟失敗，不建立 tag 與 Release；`::error::` 說明確認最後更新 stack 的 run，並列出檔案 |
| 略過時比對指令本身失敗（結束碼不是 0 或 1） | 略過（成功），輸出「無法比對」的 warning，不判斷先後 |
| release job 取不到 `main`、讀不到版號或比對失敗 | 新步驟失敗，不建立 tag 與 Release；`::error::` 說明排除原因後可重跑 |
| 版號已有 tag，tag 建在比這次 commit 新的 commit 上（被檢查的 commit 是它的祖先），部署內容不同 | 略過（成功），沒有新的 warning，只輸出一行一般文字說明 tag 已包含這次的內容 |
| 版號已有 tag，兩個 commit 分岔或找不到 tag | 略過（成功），輸出「無法比對」的 warning |
| 版號沒有 tag 且不等於 `main` 的版號 | 照舊在版號步驟失敗，新步驟不執行 |

**Interface**：

- `deploy-component.yml` 新增輸入 `image_source_paths`（`type: string`、`required: false`、`default: ""`）。
- `Validate inputs` 加上 `id: inputs`，輸出 `deploy_content_paths`。build job 新增輸出 `deploy_content_paths`，deploy job 以 `needs.build.outputs.deploy_content_paths` 讀取，並以同名的 job 輸出轉交給 release job（`needs.deploy.outputs.deploy_content_paths`）。
- 新步驟的名稱：
  - `Verify deployed content matches main`（build job）
  - `Verify deployed content still matches main`（deploy job）
  - `Warn if deployed content changed since the release tag`（build job）
  - `Verify deployed content still matches main before release`（release job，緊接在 `Create release` 之前）
- `backend-cd.yml`、`backend-go-cd.yml` 傳入上表的 `image_source_paths`；`platform-cd.yml` 不變。

**Acceptance criteria**：

- **行為測試**：新檔 `infra/contract/workflows/content_check_behavior_test.go` 沿用 `skip_steps_behavior_test.go` 的工具（臨時 repo、步驟取出、執行與輸出檢查），在臨時 git repo 中實際執行三個新步驟的腳本，涵蓋 delta spec 的每個情境與範例。
- **靜態看守**：
  - 三個新步驟的條件與位置。
  - build 與 deploy 的比對腳本逐字相同。
  - 略過時的新步驟沒有 `exit 1` 與 `continue-on-error`。
  - release job 的新步驟緊接在 `Generate release notes` 之後、`Create release` 之前，部署內容取自 `needs.deploy.outputs.deploy_content_paths`；deploy job 的輸出 `deploy_content_paths` 等於 `needs.build.outputs.deploy_content_paths`；`release` 的 `needs` 仍只有 `deploy`。
  - release job 的新步驟不使用 `mapfile`、`readarray`、`declare -A` 與 `local -n`（bash 3.2 沒有）。
  - release job 的新步驟的 env 是 `DEPLOY_CONTENT_PATHS`、`VERSION`（`needs.deploy.outputs.version`）、`VERSION_FILE` 與 `VERSION_FORMAT`（取自輸入）、`RUN_ATTEMPT`（`github.run_attempt`）與 `DEPLOY_RUN_ATTEMPT`（`needs.deploy.outputs.run_attempt`），它的 `read_version` 和另外三份逐字相同；deploy job 的輸出 `run_attempt` 是 `${{ github.run_attempt }}`。
  - `Validate inputs` 對 `image_source_paths` 的驗證：有映像時缺少、沒有映像時有值、路徑不在 `build_context` 底下、含 `..`、只有排除行，都要失敗。這項以實際執行腳本的方式驗證，比照 `image_inputs_behavior_test.go`。
  - 三條線傳入的 `image_source_paths` 等於上表。
- **既有測試**：鎖住 `deploy-component.yml` 輸入清單或步驟順序的既有測試，例如 `backend_cd_test.go`、`platform_cd_test.go`，依新的輸入與步驟更新，不放寬其他斷言。
- **CI**：`infra/contract` 的 `go test -race -count=1 ./...` 與 Infra CI 的 actionlint 通過。

**Scope**：

- 範圍內：
  - `deploy-component.yml`（包含 release job 的新步驟與 deploy job 的新輸出）、`backend-cd.yml`、`backend-go-cd.yml`
  - `infra/contract/workflows` 的測試
  - `infra/README.md`、`CLAUDE.md`
- 範圍外：
  - 版號步驟本身與兩個既有的略過步驟
  - `deploy-test.yml`
  - 三個元件的原始碼與版號
  - #63 的共用流程重構

## Risks / Trade-offs

- [release job 比對之後、tag 推上去之前合併的 B] → 這段時間只剩 `Create release` 建立 tag 與 Release 的時間（預估數秒，沒有量測；合併後的 CD run 可從步驟時間確認），B 的 run 之後會略過。這時 tag 在比 B 舊的 A 上，B 的 run 會輸出「部署內容自 tag 以來不同、要再 bump」的 warning 並列出檔案，維運者看得到，再 bump 一次即可部署，不要重跑 B（重跑仍會因 tag 已存在而略過）。完全消除這個時間窗要協調同版號修正的合併與發版（例如合併前確認前一個 CD run 已結束），超出這個 change 的範圍；PR #131 的 LKAIKit 審查同意以「建立 tag 前的最後一次比對」為截止點，前提是 spec、`CLAUDE.md` 與 `infra/README.md` 寫明這個情況的處理方式。
- [A 的 release job 失敗時，正式環境短暫是 A 的舊內容] → B 的 run 在 A 之後執行並部署 B 的內容；`::error::` 寫明確認 B 的 run 有部署、不要重跑 A。
- [release job 的腳本只在 macOS 的 bash 3.2 執行，合約測試在 Linux 的 bash 5 執行] → 看守測試禁止 bash 4 才有的語法；另在本機 macOS 以 `/bin/bash`（3.2）實際執行這個步驟的腳本一次，結果記在 tasks。
- [build、deploy 的版號步驟與內容比對步驟各自 fetch，兩者看到的 `main` 可能不同] → 兩步之間只有幾秒；看到的 `main` 若在中間改用新版號，結果是舊版號照常部署後立刻由排隊的新版號 run 覆蓋，或以不精確的訊息失敗而由新版號 run 部署，都不會讓正式環境停在舊內容。改成每個關卡只 fetch 一次、版號與內容都對同一個 SHA 驗證，要調整既有版號步驟的看守，移到後續 issue（PR #131 第三輪 LKAIKit 審查提出）。
- [只重跑 release 時，git 歷史不代表最後實際部署的 commit] → 同一個版號有多次部署而 release 都失敗，又有還原部署內容的 commit 而它的 CD 被取消時，比對「之後仍宣告同一個版號的最後一個 commit」或 `origin/main` 可能放行較舊的 commit（PR #131 第四輪 LKAIKit 審查提出）。這需要一連串故障同時發生；#80 之前只重跑 release 一律建立 tag，問題更大。徹底解決要在 stack 更新成功後留下可依發版線與版號查證的部署紀錄，release job 以它確認，追蹤在 #133（含沿 `main` 的第一父系掃描與讀不到版號時回報無法確認；目前 `main` 要求線性歷史，合併提交進不來）。`infra/README.md` 寫明這種情況要先確認正式環境的內容再處理。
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
   - 有 bump 的 run 的 release job：新步驟輸出「部署內容和 main 相同」，照常建立 tag 與 Release。
3. 回復：還原這個 change 的合併 commit。workflow 回到只比對版號，不影響已部署的資源。
