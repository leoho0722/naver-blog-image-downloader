## Context

01-align-backend-ci 把 Backend CI 的 Ruff 與 Backend Go CI 的 gofmt 拆成唯讀的檢查 job 與 PR 專用的修正 job（`lint-autofix`、`format-autofix`）：來自本 repo 的 PR 上有格式問題時，檢查 job 維持通過，由修正 job 修正、確認沒有剩餘問題後推回 PR 分支。Web CI 更早就拆成唯讀的 `build-and-test` 與可寫入的 `format-autofix`（fix-ai-parser-pr-review-findings 的決策「Web CI 拆成唯讀建置與寫入自動修正兩個 job」）。三個修正 job 目前都以 `GITHUB_TOKEN`（job 層級 `contents: write`）推送，而 GitHub 官方文件寫明：`GITHUB_TOKEN` 觸發的事件除了 `workflow_dispatch`、`repository_dispatch` 之外不會建立新的 workflow run；改用 GitHub App 的安裝 token 或個人 token 推送，才會像一般推送一樣觸發 workflow。

結果是自動修正成功後，PR 最新的 commit 上沒有任何檢查結果。目前 `main` 沒有分支保護，不影響合併；一旦使用者設了必要檢查，每次自動修正成功都會讓 PR 停在「等待檢查回報」。01-align-backend-ci 在 PR 53 只先在 `infra/README.md` 與三份後端 README 寫明這個限制與暫時做法（在本機取得修正後再推一個 commit），並記錄在它的 design「修正推回的 commit 不會觸發 CI：這次只修正文件」；使用者決定（2026-12-05）另開這個 change 改用 GitHub App 的安裝 token，隨後也決定 Web CI 的修正 job 一併改用。

必要檢查還有另一個限制：Backend CI、Backend Go CI、Web CI、Infra CI 都有 paths 過濾，整個 workflow 沒觸發時它的檢查會停在 Pending（01-align-backend-ci 的 design「必要檢查與 paths 過濾：這次只修正建議」）。使用者決定另開 change、四個 CI 一起設計不受 paths 過濾影響的必要檢查；這個 change 不處理它，但兩者要都完成，必要檢查才能完整運作。這個 change 本身不依賴它：即使沒有設必要檢查，App token 也讓修正後的 commit 跑到測試與其他檢查。

這個 change 依賴 01-align-backend-ci：修改的是它建立的兩個修正 job，以及它在 `infra/contract/workflows` 建立的看守規則（`requireOnlyJobCanWrite`、`isWritableJob`、`checkoutProblems` 等）。01-align-backend-ci 已合併（PR #53，`2755273`）並封存（PR #54，`6d9067e`）。

GitHub App 已由使用者建立並安裝（2026-12-05）：名稱 `naverblog-image-downloader-autofix`，只安裝到這個 repo，Repository permissions 只有 Contents: Read and write（Metadata: Read-only 為 GitHub 強制），沒有 Workflows 權限，未啟用 webhook；bot 身分是 `naverblog-image-downloader-autofix[bot]`（user id `365072259`）；repo 變數 `AUTOFIX_APP_CLIENT_ID` 與 secret `AUTOFIX_APP_PRIVATE_KEY` 都已設定。

## Goals / Non-Goals

**Goals:**

- 三個修正 job 推回的 commit 會觸發 PR 上的所有 workflow，自動修正成功後，PR 最新的 commit 有完整的檢查結果，不必再手動推一個 commit。
- 寫入權限只在需要的地方：App token 只要求 `contents: write`、只涵蓋這個 repo，只有修正 job 讀得到私鑰；`GITHUB_TOKEN` 在三份 CI workflow 都沒有寫入權限。
- 設定缺少時明確失敗，不悄悄退回不會觸發 CI 的推送方式。
- 以看守測試鎖住上述規則（Web CI 第一次有看守測試），文件拿掉暫時做法。

**Non-Goals:**

- 不處理 paths 過濾造成的必要檢查 Pending，由另一個 change 處理。
- 不建立 GitHub App、不設定變數與 secret、不修改分支保護，這些由使用者在 GitHub 上操作（已完成）。
- 不改後端兩個修正 job 修正與確認的方式（先修正、確認沒有剩餘問題才推送、修不掉就不推回並失敗），也不改它們共用的排隊 concurrency group 的名稱與 `cancel-in-progress: false`。
- 不把 Web CI 其餘部分對齊後端 CI：`build-and-test` 的 checkout 仍取 `github.head_ref || github.ref_name`（fork 的 PR 會在 checkout 失敗，或取到本 repo 同名的分支），不加 workflow 層級的 concurrency，修正後不另外確認再推送；需要時另開 change。`pnpm/action-setup` 的 SHA 固定不在此列，見「Web CI 修正 job 的配套」。

## Decisions

### 以 GitHub App 的安裝 token 推送

修正 job 在推送前以 `actions/create-github-app-token`（以 commit SHA 固定，註解標明版本）產生安裝 token。這是官方文件建議、讓 workflow 內的推送觸發其他 workflow 的做法之一。

不採用的做法：

- 個人 token（PAT）：綁定個人帳號，帳號權限變動或 token 過期就會失效，權限也較難只限定在這個 repo。
- 推回後以 `workflow_dispatch` 在新的 commit 上重跑 CI：要給修正 job 加上 `actions: write`，而且只補得到自己那個 workflow，Infra CI、PR AI Review 若列為必要檢查仍會卡住。01-align-backend-ci 的 design「修正推回的 commit 不會觸發 CI：這次只修正文件」已記錄這個取捨，這裡沿用。
- 繼續只靠文件的暫時做法：設了必要檢查後每次自動修正成功都要手動再推一次，自動修正失去意義。

### token 的範圍與設定的存放位置

- **App 本身**（使用者已建立）：Repository permissions 只給 Contents: Read and write（Metadata: Read-only 是 GitHub 強制的預設），不給 Workflows 權限，不啟用 webhook，只安裝到這個 repo。沒有 Workflows 權限時，App token 無法推送 `.github/workflows` 底下的改動；Ruff、gofmt 與 Prettier 只改 `apps/backend`、`apps/backend-go`、`apps/web` 的程式，不受影響。
- **token**：`permission-contents: write` 是唯一的 `permission-*` 輸入，`repositories: ${{ github.event.repository.name }}` 只涵蓋這個 repo；action 預設在 job 結束時撤銷 token（不設 `skip-token-revoke`）。不允許 `owner` 輸入：沒設時預設是目前 repo 的擁有者；設了 `owner` 時 token 對應 `<owner>/<repositories>`，App 日後若也安裝到別的帳號，token 會涵蓋那個帳號底下同名的 repo，「只涵蓋這個 repo」就守不住（2026-12-05 程式碼審查提出，三份 workflow 都沒有用到 `owner`）。
- **Client ID 放 repo 變數 `AUTOFIX_APP_CLIENT_ID`，私鑰放 secret `AUTOFIX_APP_PRIVATE_KEY`**：action 的 `client-id` 輸入取代已標為 deprecated 的 `app-id`；Client ID 不是機密，放變數方便查看，私鑰才是機密。
- 來自 fork 的 PR 拿不到 secret；修正 job 只在來自本 repo 的 PR 上執行（後端兩個本來就是，Web 的這次補上，見「Web CI 修正 job 的配套」）。

### GITHUB_TOKEN 降為唯讀，看守規則跟著改

寫入改由 App token 負責後，後端兩個修正 job 的 `permissions` 從 `contents: write` 降為 `contents: read`，Web 的修正 job 降為 `contents: read`、`packages: read`；三份 CI workflow 都不再有任何 job 以 `GITHUB_TOKEN` 寫入。

看守規則的調整：

- 01-align-backend-ci 的「只有修正 job 能寫入」（`requireOnlyJobCanWrite`）改為兩條規則：沒有任何 job（含 workflow 層級）以 `GITHUB_TOKEN` 寫入；只有修正 job 引用 `secrets.AUTOFIX_APP_PRIVATE_KEY`。
- `isWritableJob` 目前只看 `permissions` 裡有沒有 write，降權後修正 job 會被當成唯讀、不再套用「第三方 action 以 commit SHA 固定」。因此改為：引用私鑰 secret 的 job 也算可寫入，固定規則照樣套用。`actions/create-github-app-token` 屬於 `actions/` 官方前綴，現行規則不要求它以 SHA 固定；這個 change 仍以 SHA 固定它，並由 App token 步驟的規則檢查。
- 規則訊息裡以「fork 的 PR 拿到的是唯讀 token」說明為何只在來自本 repo 的 PR 執行的地方，改為 fork 的 PR 拿不到 App 的私鑰；說法跟著推送憑證的來源調整。

這延伸了 01-align-backend-ci 的「Lint 與格式修正拆成唯讀檢查與 PR 專用的修正 job」：拆分方式不變，只改寫入憑證的來源，所以不標為取代。

### checkout 改用 App token

修正 job 先產生 token，再以 `actions/checkout` 的 `token` 輸入使用它：checkout 留在 `.git/config` 的憑證就是 App token，原本的 `git push` 不必改寫。

不採用 `gh auth setup-git`：它多一個設定 git 憑證的步驟，效果相同。

看守規則要求：App token 步驟排在 checkout 之前，checkout 的 `token` 等於 `${{ steps.<App token 步驟的 id>.outputs.token }}`。修正 job 之後執行的 `uv sync` 與 ruff、gofmt、`pnpm install --ignore-scripts` 與 Prettier 讀得到這個憑證，和改版前讀得到可寫入的 `GITHUB_TOKEN` 相同。這些工具都由 PR 分支決定：ruff 的版本來自 PR 分支的 `uv.lock`，gofmt 來自 `go.mod` 指定的 Go 版本，Prettier 的版本來自 PR 分支的 lockfile，Prettier 還會載入 PR 分支上的設定檔（例如 `prettier.config.js`）與 plugin，這些都可能是可執行的程式。修正 job 只在來自本 repo 的 PR 上執行，PR 作者本來就有這個 repo 的寫入權限；App 也沒有 Workflows 權限，所以風險和改版前相同。Web 以 `--ignore-scripts` 不執行相依套件的安裝腳本（維持現狀），這是減少不必要執行的程式，不是隔離（2026-12-05 PR #55 的 AI 審查指出原本「不執行 PR 的程式」的說法不精確）。

### 修正 commit 的作者改為 App 的 bot

推送身分變成 App 之後，commit 作者也改為 `<app-slug>[bot]`，email 是 `<user-id>+<app-slug>[bot]@users.noreply.github.com`，和實際推送的身分一致，PR 的時間軸上看得出是哪個 App 推回的。這個 repo 的 App 對應 `naverblog-image-downloader-autofix[bot]` 與 `365072259+naverblog-image-downloader-autofix[bot]@users.noreply.github.com`。

`app-slug` 取自 action 的輸出，user id 以 App token 呼叫 `gh api "/users/<app-slug>[bot]" --jq .id` 取得，這是 action README 的做法；不把 slug 與 id 寫死在 workflow，App 更名或重建時不必改 workflow。commit 訊息維持 `style: 自動修正程式碼風格 (Ruff)`、`style: 自動修正程式碼風格 (gofmt)`、`style(web): 自動修正程式碼格式 (Prettier)`。

### 設定缺少時先失敗並說明

在產生 token 之前加一個檢查步驟，以 `${{ vars.AUTOFIX_APP_CLIENT_ID != '' }}` 與 `${{ secrets.AUTOFIX_APP_PRIVATE_KEY != '' }}` 判斷兩者是否已設定，不把私鑰本身放進步驟的環境變數。任一個沒設定，就輸出 `::error::`，白話說明要在 repo 設定哪個變數或 secret（指向 `infra/README.md` 的說明），然後 `exit 1`。

不悄悄退回 `GITHUB_TOKEN` 推送：退回會讓 PR 又停在等待檢查，而且不容易察覺。

### checkout 之前的步驟在 repo 根目錄執行

三個修正 job 都以 job 層級的 `defaults.run.working-directory` 指定預設工作目錄（`apps/backend`、`apps/backend-go`、`apps/web`），但設定檢查步驟排在 checkout 之前，那時這些資料夾還不存在，run 步驟會因找不到工作目錄而失敗。actionlint 不檢查這種情況，只有修正 job 真的被觸發時才會發現（3.1–3.3 實作時發現，2026-12-05）。因此設定檢查步驟以 `working-directory: .` 在 repo 根目錄執行，並加上看守規則：修正 job 中排在第一個 `actions/checkout` 之前的 run 步驟必須自己指定 `working-directory`。實際生效的預設工作目錄以 job 層級為準，job 層級沒設時看 workflow 層級的 `defaults.run.working-directory`（GitHub 對兩層 `defaults` 的規則），所以日後把預設工作目錄移到 workflow 層級時，規則仍然有效。

### Web CI 的修正 job 一併改用 App token

**Supersedes**: 02-push-autofix-with-app-token / 不改 Web CI 的 `format-autofix`（見 Open Questions）。

使用者決定（2026-12-05）Web CI 的 `format-autofix` 也改用同一個 App 的安裝 token：它有和後端相同的限制（以 `GITHUB_TOKEN` 推回的 commit 不觸發 CI），只改後端的話，同時改到 Web 的 PR 在 Web 的修正推回後仍會停在等待檢查。做法和後端兩個修正 job 相同：檢查變數與 secret → 產生 App token → 以 App token checkout → 安裝與修正 → 以 App 的 bot 身分 commit 並推回。

`GITHUB_TOKEN` 保留 `packages: read`：`pnpm install` 要以 `NODE_AUTH_TOKEN: ${{ github.token }}` 讀取 GitHub Packages 上的 `@leoho0722` 套件，App 沒有 Packages 權限、也不為此加權限。這延伸 fix-ai-parser-pr-review-findings 的「Web CI 拆成唯讀建置與寫入自動修正兩個 job」：拆分方式不變，只改寫入憑證的來源。

### Web CI 修正 job 的配套

Web 的修正 job 讀得到私鑰之後，要符合和後端修正 job 相同的看守規則，因此一併補上：

- **只在來自本 repo 的 PR 執行**：`format-autofix` 的 `if` 加上 `github.event.pull_request.head.repo.full_name == github.repository`。fork 的 PR 拿不到 secret，沒有這個條件時，設定檢查步驟會誤報「沒有設定 secret」。`build-and-test` 最後的「main 上格式不符就失敗」步驟改為和後端相同的「不會自動修正時失敗」：條件是格式檢查失敗，且 `(github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name != github.repository)`；原本只看 `push`，手動執行時的格式問題會被悄悄放過，fork 的 PR 也會被放過。由 `requireAutofixFallback` 看守。
- **加入共用的排隊 group**：`format-autofix` 設 job 層級的 `concurrency`，group 是 `autofix-pr-${{ github.event.pull_request.number }}`、`cancel-in-progress: false`，和後端兩個修正 job 完全相同，三個修正 job 推到同一個 PR 分支時排隊執行，後執行的 checkout 時已包含前一個的修正。01-align-backend-ci 的 Non-Goal 已記錄「之後要處理時讓它使用同一個 group 名稱即可」，這裡照做。後端兩個 workflow 裡說明 group 的註解（「兩個修正 job」）改為三個。
- **`pnpm/action-setup` 以 commit SHA 固定**：讀得到私鑰的 job 一樣要以 SHA 固定第三方 action（`requireWriteJobsPinThirdPartyActions`）；`build-and-test` 也改用同一個 SHA，兩個 job 引用完全相同（`requireSameActionRef`），和 Backend CI 的 `astral-sh/setup-uv` 做法一致。01-align-backend-ci 的 Non-Goal 已記錄「之後可比照 Backend CI 改以 SHA 固定」。
- **不還原快取**：`format-autofix` 的 `pnpm/action-setup` 明確設 `cache: false`（預設就是 false，明寫讓看守規則檢查得到）；`actions/setup-node` 拿掉 `cache: pnpm` 與 `cache-dependency-path`，並設 `package-manager-cache: false`。`apps/web/package.json` 沒有 `packageManager` 欄位，setup-node 的自動快取目前不會啟動，明寫 false 是避免日後加了欄位後悄悄開啟；setup-node 的 README 也建議權限較高的 workflow 關閉自動快取。和 01-align-backend-ci「可寫入的修正 job 關閉快取」的理由相同：快取內容可能被別的 run 寫入，會把修正推回 repo 的 job 不還原快取。`build-and-test` 是唯讀 job，維持 `cache: pnpm`。

排隊的限制：GitHub 的 concurrency group 預設最多只有一個 pending，第三個排進來時，原本 pending 的那個會被取消。`queue: max` 可以讓多個 pending 排隊，但 Infra CI 使用的 actionlint 1.7.12 不認得 `queue`（2026-12-05 實測：`unexpected key "queue" for "concurrency" section`），所以不使用。三個修正 job 同時要排隊時（同一個 PR 同時有 Python、Go 與 Web 的格式問題），被取消的那個要靠執行中的修正 job 真的推回：推回的 commit 觸發新的 run，由新的 run 重新判斷並修正，代價是較舊的 commit 上留下一個被取消的 job。執行中的修正 job 沒有推回時（後端推回前的確認失敗、Prettier 遇到語法錯誤、設定檢查或產生 App token 失敗），不會有新的 run，被取消的修正沒有人補：那個 workflow 的檢查 job 在來自本 repo 的 PR 上維持通過，只留下一個顯示為已取消的修正 job，要等下一次推送或在 Actions 頁面重新執行（Re-run）那個 run 才會處理；`infra/README.md` 寫明看到已取消的修正 job 時的處理方式（2026-12-05 PR #55 的 AI 審查指出原本「修正仍會推回」的說法過度）。

### 推回後的連鎖執行

App token 推回的 commit 會觸發 `pull_request` 的 `synchronize`，這時：

- Backend CI 與 Backend Go CI 的 workflow 層級 concurrency（同一個 PR 新的 run 取消舊的）會取消舊 run 裡還沒跑完的 job。推送是修正 job 的最後一步，取消舊 run 不影響已完成的推送。Web CI 沒有 workflow 層級的 concurrency，舊 run 會跑完。
- 新 run 在修正後的 commit 上重新檢查：推回前已修正，所以檢查 job 通過、修正 job 略過，不會循環推送。
- 另一個 workflow 的修正 job 若正在排隊（共用 `autofix-pr-<PR 編號>`）：後端的舊 run 被取消後，由新 run 在包含前一個修正的 commit 上重新判斷；Web 的舊 run 不會被取消，它排到時 checkout PR 分支最新的 commit，Prettier 沒有要改的東西就不 commit，`git push` 也沒有東西要推。
- PR AI Review 也會在推回的 commit 上再執行一次。

### 版號

依專案規範，CI 與開發者工具的改動屬於 patch。

- **後端**：這個 change 修改 `.github/workflows/backend-ci.yml` 與 `apps/backend` 底下的 README，兩者都在 Backend CI 的 `push` 觸發路徑內：合併到 `main` 後 Backend CI 成功會接著觸發 Backend CD，而 CD 在版號沒有 bump 時會失敗。所以在 `apps/backend` 以 `uv version --bump patch` 在 01-align-backend-ci 發布的版本之上加一個 patch，`uv.lock` 一併更新。
- **Web**：修改 `.github/workflows/web-ci.yml` 與 `apps/web/CLAUDE.md`，`apps/web/package.json` 的版號由 1.8.0（已發布為 `web-v1.8.0`）改為 1.8.1。合併後 Web CI 成功會觸發 Web CD，建立 `web-v1.8.1` 的 tag 與 Release；Web CD 不部署。
- **Backend Go**：`apps/backend-go/VERSION` 不 bump：Backend Go CD 在版號沒有 bump 時只略過並輸出 notice，和 01-align-backend-ci 的做法相同。

## Implementation Contract

**可觀察的行為（來自本 repo 的 PR，有 Ruff、gofmt 或 Prettier 能修正的問題）：**

- 修正 job 依序執行：檢查變數與 secret → 產生 App token → 以 App token checkout PR 分支最新的 commit → 修正 →（後端兩個）確認沒有剩餘問題 → 以 App 的 bot 身分 commit 並推回。
- 推回的 commit 會觸發 Backend CI、Backend Go CI、Web CI 與 PR 上其他符合條件的 workflow；PR 最新的 commit 有完整的檢查結果，修正 job 在新的 run 裡顯示為略過。
- 三個修正 job 排隊執行，不會同時推送。

**失敗情況：**

- 變數 `AUTOFIX_APP_CLIENT_ID` 或 secret `AUTOFIX_APP_PRIVATE_KEY` 沒有設定：修正 job 在產生 token 前以 `::error::` 說明缺少哪一個並失敗，不推回任何修正。
- App 沒有安裝到這個 repo，或私鑰錯誤：產生 token 的步驟失敗，修正 job 失敗、不推回。
- 後端修正後仍有修不掉的問題：維持 01-align-backend-ci 的行為，不推回並失敗。Prettier 遇到語法錯誤時 `pnpm format` 失敗，修正 job 在推送前停止。
- Web CI 在 push、手動執行與 fork 的 PR 上格式不符：`build-and-test` 失敗（原本只有 push 會失敗）。

**不變的部分：**

- push 到 `main`、手動執行與來自 fork 的 PR 不自動修正。
- 後端兩個修正 job 共用的排隊 group 名稱與 `cancel-in-progress: false` 不變，Web 的修正 job 加入同一個 group。
- Web 的修正 job 仍以 `--ignore-scripts` 安裝依賴，`GITHUB_TOKEN` 仍可讀取 GitHub Packages。

**看守測試（`infra/contract/workflows`）在下列情況失敗：**

- 修正 job 沒有剛好一個以 commit SHA 固定的 `actions/create-github-app-token` 步驟。
- App token 步驟的 `client-id` 不是 `${{ vars.AUTOFIX_APP_CLIENT_ID }}`，或 `private-key` 不是 `${{ secrets.AUTOFIX_APP_PRIVATE_KEY }}`。
- App token 步驟要求了 `permission-contents: write` 以外的權限、`repositories` 沒有限定在這個 repo，或設了 `owner`。
- checkout 沒有使用 App token，或 App token 步驟排在 checkout 之後。
- 任何 job 或 workflow 層級以 `GITHUB_TOKEN` 寫入。
- 修正 job 以外的 job 引用私鑰 secret。
- 讀得到私鑰的 job 用了沒有以 SHA 固定的第三方 action。
- 修正 job 中排在 checkout 之前的 run 步驟沒有自己指定 `working-directory`，而 job 層級（或 job 沒設時 workflow 層級）有預設工作目錄。
- Web CI：`format-autofix` 的 `if` 沒有限定 `pull_request` 與來自本 repo 的 PR、沒有接上 `build-and-test` 的 `format_failed`；`build-and-test` 最後一個步驟不是「不會自動修正時失敗」；`format-autofix` 不在 `autofix-pr-<PR 編號>` group 或 `cancel-in-progress` 不是 false；兩個 job 的 `pnpm/action-setup` 引用不同；`format-autofix` 的 `pnpm/action-setup` 沒有 `cache: false`、`actions/setup-node` 沒有 `package-manager-cache: false` 或設了 `cache`。

**範圍：**

- 只改 `.github/workflows/backend-ci.yml`、`.github/workflows/backend-go-ci.yml`、`.github/workflows/web-ci.yml`、`infra/contract/workflows` 的看守規則與測試（新增 `app_token_rules_test.go`、`web_ci_test.go`、`working_directory_rules_test.go`）、`infra/README.md`、三份後端 README、`apps/web/CLAUDE.md`，以及後端與 Web 的版號（`apps/backend/pyproject.toml`、`apps/backend/uv.lock`、`apps/web/package.json`）。
- 不改 CD 與任何應用程式碼。
- 能力層級可觀察的行為（API、擷取、打包、Web 介面）不變。

## Risks / Trade-offs

- [App 的私鑰外洩，持有者可以寫入這個 repo] -> App 只有 Contents 讀寫、只安裝到這個 repo、沒有 Workflows 權限；私鑰只存在 secret、只有修正 job 讀得到（看守測試檢查），token 在 job 結束時撤銷；外洩時在 App 設定撤銷私鑰並產生新的。
- [`main` 沒有分支保護時，App token 能直接推到 `main`] -> 和現在可寫入的 `GITHUB_TOKEN` 相同；修正 job 只在 PR 上執行，推送目標是 PR 分支（checkout 的 `ref` 是 PR 分支）。
- [日後移除 App 或設定] -> 來自本 repo 的 PR 有格式問題時修正 job 會失敗，錯誤訊息說明要設定什麼。
- [每次自動修正都會多跑一輪 CI 與 PR AI Review] -> 這正是讓必要檢查能運作所需要的；修正 job 只在有問題時執行，次數和現在相同。
- [三個修正 job 同時排隊時，其中一個 pending 會被取消] -> 見「Web CI 修正 job 的配套」的排隊限制：執行中的修正 job 推回時，由推回的 commit 觸發的新 run 補上；它沒有推回時，被取消的修正要等下一次推送或手動重新執行那個 run，處理方式寫在 `infra/README.md`。
- [修正 job 會執行 PR 分支決定的工具與設定（ruff、gofmt、Prettier 的版本，以及 Prettier 的設定檔與 plugin），它們讀得到 checkout 留下的 App token] -> 修正 job 只在來自本 repo 的 PR 上執行，PR 作者本來就有寫入權限；App 只有 Contents 讀寫、沒有 Workflows 權限，token 只涵蓋這個 repo、job 結束時撤銷；風險和改版前使用可寫入的 `GITHUB_TOKEN` 相同。
- [Web CI 在 fork 的 PR 上本來就無法正確 checkout] -> `build-and-test` 以 `github.head_ref` 為 `ref` checkout 本 repo，fork 的分支不存在時 checkout 失敗；屬既有問題，不在這次範圍（見 Non-Goals）。
- [`actions/create-github-app-token` 與 `pnpm/action-setup` 的版本要手動更新] -> repo 沒有 Dependabot 或 Renovate；以 commit SHA 固定並在註解標明版本，升級時連同 SHA 一起改，和其他以 SHA 固定的 action 相同。

## Migration Plan

1. 使用者建立 GitHub App，安裝到這個 repo，設定變數 `AUTOFIX_APP_CLIENT_ID` 與 secret `AUTOFIX_APP_PRIVATE_KEY`（tasks 1.1，已於 2026-12-05 完成）。
2. 以最新的 `main`（已含 01-align-backend-ci）建立實作分支，實作並在 PR 上驗收：故意推入 Python、Go 與 Web 格式不符的 commit，確認推回的 commit 觸發 CI。
3. 合併後，必要檢查還要等不受 paths 過濾影響的設計（另一個 change）完成才適合設定，屆時依 `infra/README.md` 設定。

**回復方式：** revert 這個 change 的 commit，修正 job 回到以 `GITHUB_TOKEN` 推送（推回的 commit 不觸發 CI 的限制回來）；App 可以在 GitHub 上解除安裝或刪除。

## Open Questions

- 這個 change 和「不受 paths 過濾影響的必要檢查」那個 change 都會修改 Backend CI、Backend Go CI 與 Web CI，先合併的一方完成後，另一方要以最新的 `main` 為基礎再實作；兩者的先後由使用者決定。
