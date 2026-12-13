前置（已滿足）：`01-share-release-workflow` 已由 #146 合併（`af253ef`），`align-infra-ci-tooling` 已由 #144 合併（`abdfb10`）；這個 change 的分支 `ci/align-web-delivery-pipeline` 從 `abdfb10` 建立。下面提到的 `deploy_component_test.go`、`release_component_test.go`、`release_lines_test.go`、`release-component.yml` 都由 01 建立。

## 1. 先寫看守測試，並確認它們失敗

- [x] 1.1 新增 `infra/contract/workflows/deploy_pages_test.go`，依 design「Deploy Pages 改成只由 Web CD 呼叫的 reusable workflow」檢查：
  - `deploy-pages.yml` 的 `on` 只有 `workflow_call`，沒有 `push`、`workflow_dispatch`，也沒有 workflow 層級的 concurrency。
  - 宣告 `VITE_API_BASE_URL`、`VITE_API_STAGE` 兩個 secret 與 `run_attempt` 輸出。
  - build job 只有 `contents: read`、`packages: read`；checkout `github.event.workflow_run.head_sha`，`persist-credentials: false`。
  - build job 的 Verify commit is on main 和 `deploy-component.yml` build job 的同名步驟逐字相同，排在安裝套件之前。
  - 組 artifact 的步驟仍把 `index.html` 複製成 `404.html`。
  - deploy job 只有 `pages: write`、`id-token: write`，宣告 `environment: github-pages`，沒有 checkout 也沒有任何 `run` 步驟，輸出 `run_attempt`。
  - 兩個 job 的 `if` 都是四個來源條件。

  驗證：`go test -race -count=1 ./workflows -run DeployPages` 失敗，原因是現在的 `deploy-pages.yml` 仍有 `push` 觸發等不符之處，不是編譯錯誤。
- [x] 1.2 改寫 `infra/contract/workflows/web_cd_test.go`，看守 delta spec 的「Web CD deploys GitHub Pages only for a new web version」、「Skipped releases warn when the version declared on main has no tag」與「Release workflows deploy only the latest content of a version」在 Web CD 上的部分。依 design「Web CD 的 job 結構：version → pages → release」與「Web 的版號關卡逐字沿用 build job 的步驟」檢查：
  - job 依序是 `version`、`pages`、`release`；workflow 層級 `permissions: {}`；concurrency 的 group 寫法和 Platform CD 相同（`web-cd`／`web-cd-skipped-<run_id>`），`cancel-in-progress: false`。
  - 三個 job 的來源條件，以及 `pages`、`release` 的略過條件。
  - `pages` 的權限與指名傳入的兩個 secret。
  - `release` 以 `uses` 呼叫 `release-component.yml`，九個輸入的值與四個 `LKAI_*` secret 照 design 的表。
  - `version` job 的步驟順序。
  - Verify commit is on main、Extract version and check release tag、Verify deployed content matches main、Report skipped release、Warn if main's version is unreleased、Warn if deployed content changed since the release tag 這幾步的 `run`、`if`、`id` 與 env 名稱，都和 `deploy-component.yml` build job 逐字相同。
  - Declare deployed content 的 id 是 `inputs`，輸出正好是 design「Web 的部署內容」那四行。
  - Cross-check web version with Node.js 在 Extract version 之後、建置之前，不同時以 `::error::` 結束。

  拿掉已不適用的舊斷言（例如 `node -p` 讀版號、release job 直接用 `./.github/actions/create-release`）。在對應 delta spec 情境的測試上方加 `spectra-scenario:` 註解。驗證：`go test -race -count=1 ./workflows -run WebCD` 失敗，原因是 `web-cd.yml` 還是舊結構。
- [x] 1.3 依 design「讀版號新增 package-json 方式，並以 Node.js 交叉比對」，在 `infra/contract/workflows/deploy_component_test.go` 讀版號的測試旁新增 `read_version` 的 `package-json` 行為測試：實際執行腳本裡的函式，輸入 spec 範例表「Reading the web version」的四種 `package.json`，確認只有頂層 `"version": "1.8.2",` 讀得到 `1.8.2`，其餘讀不到或不是三段。在 `release_component_test.go` 的 Validate release inputs 合格案例表（`releaseComponentValidCases`）新增 Web 的一組輸入：`component_name` 是 `Web`、`tag_prefix` 是 `web-v`、`tag` 是 `web-v1.8.2`、`version` 是 `1.8.2`、`version_format` 是 `package-json`、`version_file` 是 `apps/web/package.json`、`release_notes_paths` 是 `apps/web`；不合格案例表維持拒絕清單外的 `version_format`。驗證：`go test -race -count=1 ./workflows -run 'ReadVersion|ReleaseInputs'` 中這些新測試失敗，原因是 `read_version` 沒有 `package-json` 分支。
- [x] 1.4 依 design「Node 與 pnpm 的版本只寫一處」與「跨線看守：Web 這一列補齊，Pages 只屬於 Web」，在 `infra/contract/workflows/web_ci_test.go` 新增：
  - Web CI 的 `push` 路徑涵蓋 Web 部署內容的每一行（比照 `TestPlatformCIReachesEveryReleasePath`）。
  - 除了 `github-scripts-test.yml` 以外，所有 workflow 的 `actions/setup-node` 都用 `node-version-file: apps/web/.node-version`、不寫 `node-version`。
  - 所有 `pnpm/action-setup` 都不寫 `version`、改以 `package_json_file: apps/web/package.json` 讀版號。
  - `apps/web/.node-version` 只有一行主版號。
  - `apps/web/package.json` 的 `packageManager` 是 `pnpm@X.Y.Z`。

  驗證：`go test -race -count=1 ./workflows -run WebCI` 中這些新測試失敗，原因是工具版本仍寫在 workflow。
- [x] 1.5 依 design「跨線看守：Web 這一列補齊，Pages 只屬於 Web」，在 `infra/contract/workflows/release_lines_test.go` 補齊 Web 這一列：改用和其他三列相同的 `callerReleaseLine`，從 `web-cd.yml` 的 `release` job 的 `with` 與 workflow 層級的 concurrency 讀出 `component_name`、版號檔、tag 前綴、concurrency group、Release Notes 路徑，CI 檔名是 `web-ci.yml`，另外列入只屬於 Web 的樣本路徑（例如 `apps/web/src/App.tsx`）。同時改寫 `TestReleaseLinesTableIsComplete` 對 Web 列的期望：呼叫端檔名、元件名稱、版號檔、tag 前綴、concurrency group、Release Notes 路徑、CI 路徑與樣本路徑都有值，區域、stacks、建置目錄、Dockerfile、ECR repository 都是空的，並更新函式上方的註解。另外新增三條 Pages 專屬規則，每條規則都要有反例測試：
  - 整個 `.github/workflows/` 只有 `deploy-pages.yml` 使用 `actions/deploy-pages`。
  - `pages: write` 只出現在它的 job，以及 `web-cd.yml` 裡以 `uses` 呼叫它的 job（workflow 層級的授予與 `write-all` 都不接受）。
  - 只有 `web-cd.yml` 呼叫 `deploy-pages.yml`。

  驗證：`go test -race -count=1 ./workflows -run ReleaseLines` 失敗，原因是 `web-cd.yml` 還沒有 concurrency 與新的 job，不是編譯錯誤。

## 2. 改 workflow、工具版本與版號

- [x] 2.1 [after: 1.3] 實作讀版號的 `package-json` 方式，依 design「讀版號新增 package-json 方式，並以 Node.js 交叉比對」：
  - 在 `deploy-component.yml` 與 `release-component.yml` 每一份 `read_version` 加上相同的 `package-json` 分支，並更新它們的註解。
  - `release-component.yml` 的 Validate release inputs 允許 `package-json`。
  - `deploy-component.yml` 的 Validate inputs 維持只允許兩種，並在註解說明原因。
  - `release-component.yml` 檔頭的「為什麼要驗證輸入」段落，以及 Get commits since last release tag、Verify deployed content still matches main before release 兩步 env 上「格式由呼叫端負責」的註解，改成同時說明 `deploy-component.yml`（由它的 build job 驗證）與 `web-cd.yml`（寫死的字面值、由看守測試確認）。

  驗證：1.3 的測試與既有的 `read_version` 逐字相同看守都通過；在 devcontainer 內以 macOS 相容的寫法審閱 sed 指令（只用 BRE 與 `\{0,1\}`）。
- [x] 2.2 [after: 1.1] 把 `.github/workflows/deploy-pages.yml` 改成只接受 `workflow_call` 的 reusable workflow，照 1.1 檢查的內容調整觸發、secret、輸出、checkout、Verify commit is on main 與兩個 job 的來源條件。改寫檔頭註解，說明它只由 Web CD 呼叫，以及為什麼沒有 concurrency 與手動觸發。驗證：1.1 的測試通過；`actionlint` 對這個檔案沒有錯誤。
  備註（2026-12-13）：本機 actionlint 1.7.12 搭配較新的 shellcheck，對 Assemble Pages artifact 的 `cp -r` 回報 SC2336（CI 的 shellcheck 較舊，不會回報）；順帶改成 POSIX 定義的 `cp -R`，行為不變。`VITE_API_*` 兩個 secret 宣告為 `required: true`（比照 `deploy-component.yml` 的 `AWS_ACCOUNT_ID`）。
- [x] 2.3 [after: 1.2, 1.5, 2.1, 2.2] 依 design「Web CD 的 job 結構：version → pages → release」與「Web 的版號關卡逐字沿用 build job 的步驟」改寫 `.github/workflows/web-cd.yml`：
  - workflow 層級改為 `permissions: {}` 並加上 concurrency。
  - `version` job 改成逐字沿用的版號關卡，加上 Declare deployed content 與 Cross-check web version with Node.js。
  - 新增呼叫 `deploy-pages.yml` 的 `pages` job。
  - `release` job 改成呼叫 `release-component.yml`。
  - 檔頭註解說明新的流程與「任何 Web 修改都要 bump 才上線」。

  驗證：1.2、1.5 的測試通過；`actionlint` 沒有錯誤；以 `git diff` 確認逐字沿用的腳本和 `deploy-component.yml` 相同。
- [x] 2.4 [after: 1.4, 2.2] 依 design「Node 與 pnpm 的版本只寫一處」讓 Node 與 pnpm 的版本只寫一處：
  - 新增 `apps/web/.node-version`（`26`）。
  - 在 `apps/web/package.json` 加上 `packageManager`（pnpm 10 當下最新的修補版，版號記在本任務備註）。
  - `web-ci.yml` 的兩個 job 與 `deploy-pages.yml` 的 build job 改用 `node-version-file` 與 `package_json_file`，並更新 format-autofix 關於 `packageManager` 與快取的註解。
  - 實作前先以 pnpm/action-setup 的 README 確認 v5 支援 `package_json_file`。不支援時改由一個步驟讀出版號再傳給 `version`，並調整 1.4 的斷言，在本任務備註寫明。

  驗證：1.4 的測試通過；在 devcontainer `boring_dijkstra` 的 `apps/web` 執行 `pnpm install --frozen-lockfile` 成功，`pnpm-lock.yaml` 沒有變更。
  備註（2026-12-13）：`packageManager` 寫 `pnpm@10.34.10`（pnpm 10 當時最新的修補版）。已以 pnpm/action-setup v5 的 README 確認支援 `package_json_file`，不需要備援做法。devcontainer 與主機都沒有可讀取 GitHub Packages 的 token（`NODE_AUTH_TOKEN`），無法在本機完整安裝；改在 devcontainer 的暫時 worktree 執行 `CI=true pnpm install --frozen-lockfile --lockfile-only`：pnpm 依 `packageManager` 自動切換到 v10.34.10，結束碼 0，`pnpm-lock.yaml` 沒有變更。完整安裝由 PR 的 Web CI（以唯讀的 github.token 安裝）確認。主機的 `apps/web/node_modules` 是主機 pnpm 12 安裝的，容器與主機共用這個資料夾，所以不在主目錄的 `apps/web` 重新安裝。
- [x] 2.5 [after: 2.4] 依 design「bump Web 的 patch 版號」，把 `apps/web/package.json` 的 `version` 從 `1.8.1` 升到 `1.8.2`。驗證：`node -p "require('./apps/web/package.json').version"` 輸出 `1.8.2`；1.3 的 `read_version` 測試以實際的 `apps/web/package.json` 也讀到 `1.8.2`；`git diff --stat apps/web/pnpm-lock.yaml` 是空的。

## 3. 文件與完整檢查

- [x] 3.1 [after: 2.3, 2.5] 更新文件：
  - `infra/README.md`：workflow 一覽改寫 Web CD 與 Deploy Pages 兩列；在「Web CD」一節說明新流程、重新部署要重跑 Web CD、改 `VITE_API_*` secret 要重新發版才生效，並說明「最後更新了 stack」對 Web 的意思是「最後部署了網站」。
  - `CLAUDE.md`：版號表的 web 列改為略過時不部署網站；同版號修正的段落改成四條發版線都適用（Web 沒有 stack）。
  - `README.md`：CI/CD 表的 Deploy Pages 列。
  - `apps/web/CLAUDE.md`：發版流程改成「bump 版號 → PR → Web CI → Web CD 部署並建立 tag」，並註明 `packageManager` 會讓本機 pnpm 自動切換版本。

  驗證：內容審閱。以 `git grep -n "Deploy Pages"` 確認現行文件（`openspec/changes/archive` 與主 spec 的 `@trace` 除外）沒有「push 就部署」的說法。
- [x] 2.6 [after: 2.3] 依 design「部署 Pages 前確認版號關卡來自同一次執行」，拒絕沿用較早一次執行的版號關卡：
  - 測試先行：`deploy_pages_test.go` 改成 `on.workflow_call.inputs` 只有必填的 `version_run_attempt`；build 與 deploy 的第一個步驟都是 Refuse a version check from an earlier attempt，兩份 `run` 逐字相同、env 分別取 `inputs.version_run_attempt` 與 `github.run_attempt`；deploy job 除了這一步沒有其他 `run`、仍不 checkout；以 bash 實際執行這段腳本，相同時結束碼 0，不同或空白時以 `::error::` 失敗（spec 範例「Re-running only the failed Pages job after web-v1.8.3 was released」）。`web_cd_test.go` 改成 `version` job 輸出五個（多 `run_attempt: ${{ github.run_attempt }}`），`pages` 的 `with` 只有 `version_run_attempt: ${{ needs.version.outputs.run_attempt }}`。
  - 實作：`deploy-pages.yml` 與 `web-cd.yml` 照上面的測試修改，兩個檔頭的重跑說明改成一律「Re-run all jobs」。
  - 驗證：先確認新測試在現行 workflow 上失敗，改完後 `infra/contract` 的 `go test -race -count=1 ./...` 通過、`actionlint` 沒有錯誤。
- [x] 3.3 [after: 2.6, 3.1] 依 design「部署 Pages 前確認版號關卡來自同一次執行」更新文件：`infra/README.md` 的 Web CD 一節與 `apps/web/CLAUDE.md` 的重新部署說明改成 Web CD 一律選「Re-run all jobs」，並說明只重跑失敗的 job 會被拒絕的原因；`infra/README.md` 的 workflow 一覽與 `infra/contract/workflows` 那列補上這個看守。驗證：內容審閱；`git grep -n "Re-run failed jobs"` 確認 Web 相關的段落沒有建議只重跑失敗的 job。
- [x] 2.7 [after: 2.6] 依 design「部署 Pages 前確認版號關卡來自同一次執行」的「artifact 名稱帶執行次數」，讓 Re-run all jobs 不會找到兩份同名的 Pages artifact：先在 `deploy_pages_test.go` 新增測試，確認上傳步驟的 `name` 與部署步驟的 `artifact_name` 都是 `github-pages-${{ github.run_attempt }}`（確認在現行 workflow 上失敗），再修改 `deploy-pages.yml`。驗證：`go test -race -count=1 ./workflows -run DeployPages` 通過、`actionlint` 沒有錯誤。
- [x] 2.8 [after: 2.7] 依 design「不在比對範圍內的建置輸入」下的「建置前確認兩個 API 設定都有值」，在 `deploy-pages.yml` 的 build job 加上 `Require API settings` 步驟（排在 `Verify commit is on main` 之後、安裝套件之前，env 只有兩個 secret）：先在 `deploy_pages_test.go` 新增 `TestDeployPagesRequiresAPISettingsBeforeInstall`（位置與 env）與 `TestDeployPagesRequireAPISettingsChecksValues`（以 bash 執行：兩者都有值才通過；缺哪個只列哪個的名稱；只有空白字元也算沒有值；輸出不含設定的值），確認在現行 workflow 上失敗，再修改 workflow 並更新 `infra/README.md` 的 secret 說明。驗證：`go test -race -count=1 ./...` 通過、`actionlint` 沒有錯誤。
- [x] 3.4 [after: 2.7, 3.3] 依 design 的 Risks「合併前由 push 觸發的 Deploy Pages run 仍可重跑」與「tag 已推送但 Release 沒有建立」更新 `infra/README.md` 的 Web CD 一節：切換後不要重跑舊的 Deploy Pages run（誤重跑要 bump 新的修補版）；重跑說明分開寫「沒有 tag」（Re-run all jobs）與「已有 tag、缺 Release」（確認遠端 tag 指向已部署的 commit，以 `gh release create <tag> --verify-tag` 補建）。驗證：內容審閱。
- [x] 3.5 [after: 3.4] 依 design 的 Migration Plan 第 3 步，合併前以 `gh run list --workflow deploy-pages.yml --json status,conclusion,headSha,createdAt` 確認沒有 `queued`、`waiting`、`pending`、`in_progress` 的 Deploy Pages run（舊的 concurrency group `pages` 不和 `web-cd` 互斥）；有的話等它結束再合併。驗證：結果記在本任務備註。
  - 備註（2026-12-13，合併前，PR #147 head `e56efcd`）：`gh run list --workflow deploy-pages.yml --status <狀態>` 對 `queued`、`waiting`、`pending`、`in_progress`、`requested` 都是 0 筆；最新一個 Deploy Pages run 是 2026-12-08 的 `completed success`。沒有進行中的舊 run。
- [x] 3.2 [after: 2.8, 3.1, 3.3, 3.4] 完整檢查：
  - 在 devcontainer `boring_dijkstra` 內，對 `infra/contract` 執行 `gofmt -l .`（沒有輸出）、`go vet ./...`、`go test -race -count=1 ./...`。
  - 在 devcontainer 內，對 `apps/web` 執行 `pnpm install --frozen-lockfile`、`pnpm test`、`pnpm build`。
  - 在主機執行 `actionlint`。

  驗證：記錄每個指令的結果，全部通過。

  - 結果（2026-12-13，PR #147 head `e56efcd`）：
    - devcontainer `boring_dijkstra`：`gofmt -l .` 沒有輸出；`go vet ./...` 通過；`go test -race -count=1 ./...` 六個套件全部 `ok`（`workflows` 19.992s）。
    - 主機：`actionlint` 沒有錯誤。
    - `apps/web`：本機無法完整安裝。主機與 devcontainer 都沒有讀 GitHub Packages（`@leoho0722` scope）的 token，而且主機的 `node_modules` 由主機的 pnpm 12 安裝、以 bind mount 共用，不能在容器裡重裝。替代檢查是在 devcontainer 執行 `CI=true pnpm install --frozen-lockfile --lockfile-only`：結束碼 0，使用 pnpm v10.34.10（`packageManager`），`pnpm-lock.yaml` 沒有變動。完整的 `pnpm install --frozen-lockfile`、`pnpm exec tsc -b`、`pnpm test`、`pnpm build`、`pnpm format:check` 由 PR 上的 Web CI（run 49130800032，job「Build, Test & Format」）在 `e56efcd` 執行並通過。

## 4. 合併後確認

- [x] 4.1 [after: 3.2, 3.5] 合併後，以 `gh run list` 與 `gh run view` 觀察合併 commit。驗證：
  - 該 commit 的 Web CI 成功，接著 Web CD 的 `version`、`pages`、`release` 都成功。
  - `web-v1.8.2` tag 與 Release「Web v1.8.2」指向合併 commit。
  - 這次 push 沒有產生名為 Deploy Pages 的獨立 workflow run。
  - 以瀏覽器開 GitHub Pages 的網址，首頁正常載入。

  結果記在本任務備註。

  - 結果（2026-12-14 觀察，合併 commit `8fbf415`，PR #147）：
    - Web CI run 49131402957 成功；Web CD run 49131465034（`workflow_run`）成功，job 依序為 Check Version、pages / Build Pages artifact、pages / Deploy to GitHub Pages、release / Release Notes & GitHub Release，全部 success。build 的 log 印出「版號關卡是這次（第 1 次）執行的判斷」、「commit 8fbf415… 位於 main」與「建置網站用的兩個 API 設定都有值」。
    - `web-v1.8.2` tag 指向 `8fbf415`；Release「Web v1.8.2」已發布（非草稿、非預先發布）。
    - `gh run list --workflow deploy-pages.yml --commit 8fbf415` 是 0 筆，沒有獨立的 Deploy Pages run（最新一個獨立 run 仍是 2026-12-08 的 push）。
    - GitHub Pages 環境最新的部署是 `8fbf415`。以 Claude in Chrome 開 https://leoho0722.github.io/naver-blog-image-downloader/：首頁正常載入（標題與 h1 都是「Naver Blog 圖片下載器」），console 沒有錯誤；不存在的路徑回 404 且內容是 SPA 的 index（含 `id="root"`），SPA fallback 正常。

## 5. 封存前

- [x] 5.1 [after: 4.1] 封存前比對這個 change 的 delta spec 中兩個 MODIFIED 區塊和當時 main 的 `openspec/specs/delivery-pipelines/spec.md`。主 spec 的同名需求在這個 change 建立之後被其他 change（例如 #139 的措辭對齊）改過時，以 `/spectra-ingest` 把 MODIFIED 區塊換成最新的文字，再加回 Web 的內容。驗證：`spectra validate 02-align-web-delivery-pipeline` 通過，`spectra archive 02-align-web-delivery-pipeline --preview --json` 沒有 conflict。
  - 結果（2026-12-14）：主 spec 最後一次修改是 #138（`7d7694c`，封存 block-stale-same-version-release），之後沒有其他 change 改過它（#139 沒有動到主 spec）。兩個 MODIFIED 區塊和 main 的同名需求比對後，差異只有 Web 的新增內容（敘述加上 Web CD、新增 Web 的範例、THEN 補上 GitHub Pages），基準文字就是 #138 之後的版本，不需要 ingest。`spectra validate` 通過；`spectra archive --preview --json` 的 blockers 是空的、沒有 conflict。
- [x] 5.2 [after: 5.1] 封存時更新主 spec `openspec/specs/delivery-pipelines/spec.md` 的 `@trace`，讓它跟上 #146 的測試搬移（對應關係依各測試檔的 `spectra-scenario` 註解）：
  - 這個 change 沒修改的兩條需求，封存不會動它們的 `@trace`，直接補上：
    - 「Backend CD deploys production through CloudFormation」：`tests` 加 `infra/contract/workflows/deploy_component_test.go`、`infra/contract/workflows/release_component_test.go`，`code` 加 `.github/workflows/release-component.yml`。
    - 「Platform CD deploys the shared infrastructure through CloudFormation」：`tests` 加 `infra/contract/workflows/deploy_component_test.go`、`infra/contract/workflows/release_lines_test.go`，`code` 加 `.github/workflows/release-component.yml`。
  - 以 MODIFIED 改寫的兩條，封存會覆蓋它們的 `@trace`：先和封存前 main 的清單取聯集，再補上：
    - 「Skipped releases warn when the version declared on main has no tag」：`tests` 加 `infra/contract/workflows/deploy_component_test.go`。
    - 「Release workflows deploy only the latest content of a version」：`tests` 加 `infra/contract/workflows/release_component_test.go`，`code` 加 `.github/workflows/release-component.yml`。

  驗證：以 `grep` 確認四條需求的 `@trace` 都列出上面的新檔，而且封存前 main 的每一個項目都還在；`spectra validate --specs` 通過。

  - 結果（2026-12-14）：封存後依上面的對應關係更新主 spec 的 `@trace`。未修改的兩條直接補上；MODIFIED 的兩條先和封存前 main 的清單取聯集，再補上新檔。比對結果：四條需求都列出上面的新檔，封存前 main 的每一項都還在（遺失 0 項）。`source` 與 `updated`：MODIFIED 的兩條是這次封存產生的 `02-align-web-delivery-pipeline`／2026-12-14，未修改的兩條維持 `block-stale-same-version-release`／2026-12-13。`spectra validate --specs` 全部通過。
