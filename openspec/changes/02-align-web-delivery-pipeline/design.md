## Context

- **Web 目前有兩條獨立的路徑**：
  - `deploy-pages.yml` 由 `push`（`apps/web/**`）或手動觸發，建置後部署到 GitHub Pages。workflow 層級 `permissions: {}`，build job 只讀，deploy job 只有 `pages: write`、`id-token: write` 而且不 checkout；concurrency group 是 `pages`。
  - `web-cd.yml` 由 Web CI 的 `workflow_run` 觸發，`version` job 以 `node -p` 讀版號並判斷 tag，`release` job 在 `xcode-27` 建立 tag 與 Release。workflow 層級 `contents: write`，沒有 concurrency，也不部署。
- **另外三條線的流程**：都經過 `deploy-component.yml`。
  - build job 依序執行：Verify commit is on main → Validate inputs（輸出 `deploy_content_paths`）→ Extract version and check release tag → Verify deployed content matches main（未略過時）→ Report skipped release / Warn if main's version is unreleased / Warn if deployed content changed since the release tag（略過時）。
  - deploy job 部署前再比對一次。
  - 發版由 `01-share-release-workflow` 抽出的 `release-component.yml` 負責，建立 tag 之前會再比對一次。
- **前置（已滿足）**：這個 change 依賴的 `01-share-release-workflow` 已由 #146 合併（`af253ef`），`align-infra-ci-tooling` 也已由 #144 合併（`abdfb10`）。這個 change 用到 01 的三樣東西：
  - Web CD 要呼叫 `release-component.yml`
  - 發版線表要加入 Web 這一列
  - 測試檔名以 01 搬移後的位置（`deploy_component_test.go`、`release_component_test.go`、`release_lines_test.go`）為準
- **01 實際做出、這個 change 要配合的部分**：
  - `release-component.yml` 的第一步 Validate release inputs 檢查七個輸入：`component_name`（`^[A-Za-z][A-Za-z0-9 ]*$`）、`tag_prefix`（`^[a-z][a-z0-9-]*-v$`）、`tag` 等於前綴加版號、`version` 是三段數字、`version_format` 只能是 `pyproject` 或 `plain-text`、`deploy_content_paths` 至少一行非空白、`deploy_run_attempt` 是正整數。`version_file` 與 `release_notes_paths` 的格式由呼叫端負責；這個檔案的檔頭與 Get commits since last release tag、Verify deployed content still matches main before release 兩步的 env 註解，目前都寫「由 `deploy-component.yml` 的 build job 驗證」。
  - `infra/README.md` 已寫明：「Re-run failed jobs」沿用原本那次執行的 workflow 檔（巢狀呼叫的 `./.github/workflows/...` 也取自同一個 commit），接線錯誤修好後重跑舊的 run 不會載入修正。
  - GitHub 的巢狀 reusable workflow 最多 10 層（01 的 `/spectra-verify` 依 GitHub 文件 Reusing workflow configurations 查證）。Web CD → `deploy-pages.yml` 與 Web CD → `release-component.yml` 都只有兩層。
  - 主 spec `delivery-pipelines` 的 `@trace` 沒有跟著 01 的測試搬移更新（01 沒有 delta spec），還列著搬移前的 `backend_cd_test.go`。
- **既有決策**：
  - change `01-manage-all-environments-with-cloudformation` 的 Non-Goals「不改變 Web 的建置與 Pages 部署流程（Web CD 只加來源檢查）」是那個 change 自己的範圍限制，不阻擋這次的修改。
  - 它的決策「CD 只部署 main 上由 push 觸發的 commit」、「Web CD 加上來源檢查」在這裡延續：Pages 部署改到 Web CD 之後，同樣只對 main 上由 push 觸發的 commit 執行。
  - change `03-unify-version-rule` 的 design 把「Web 部署改成先過 CI 與版號關卡、抽出共用的發版流程」排給 CI/CD 第二批，就是這次。

## Goals / Non-Goals

**Goals:**

- GitHub Pages 只由 Web CD 部署，順序是 Web CI 成功 → 版號關卡 → 建置與部署 → 建立 tag 與 Release；每個 `web-v<版號>` 都對應一次成功的部署（單向：`release` 失敗時新網站已上線、最新的 tag 仍是上一版，線上的 commit 以最後一次 `pages` 成功的 run 為準）。
- Web CD 套用另外三條線同一套部署內容比對與略過時的提醒，步驟逐字相同，由看守測試確認。
- Web CD 的權限、concurrency 與來源條件和另外三條線同一個形狀。
- Node 與 pnpm 的版本只寫一處。
- 合併後第一個 Web CD run（`1.8.2`）實際走過新流程。

**Non-Goals:**

- #81、#132、#133、#134 與 #139 不併入，重疊的檔案與建議順序見 proposal 的 Non-Goals 與下方 Risks。
- 不把版號關卡抽成 Web 與 `deploy-component.yml` 共用的 reusable workflow（見決策「Web 的版號關卡逐字沿用 build job 的步驟」）。
- 不改 Web 的建置內容、Vite 設定、畫面，也不把 GitHub Pages 納入 IaC。
- 不處理 cfn-lint 與 `infra/contract` 的格式自動修正（`align-infra-ci-tooling`），也不改 `github-scripts-test.yml` 的 Node 版本。

## Decisions

### Deploy Pages 改成只由 Web CD 呼叫的 reusable workflow

- **觸發**：`deploy-pages.yml` 的 `on` 只剩 `workflow_call`，移除 `push` 與 `workflow_dispatch`，也移除 workflow 層級的 `concurrency: pages`。concurrency 改由呼叫端 Web CD 在 workflow 層級設定，避免巢狀的 group 互相卡住，理由和 `deploy-component.yml` 檔頭「這裡刻意不設任何 concurrency」相同。
- **build job（Build Pages artifact）**：
  - 改為 checkout `github.event.workflow_run.head_sha`，`fetch-depth: 0`，`persist-credentials: false`。
  - 接著執行和 `deploy-component.yml` build job 逐字相同的 Verify commit is on main。repo 是公開的，沒有憑證也能匿名 fetch。
  - 其餘步驟（安裝、建置、組 artifact 時複製 `404.html`、上傳）不變。
- **deploy job（Deploy to GitHub Pages）**：維持不 checkout、不執行任何 repo 內的程式、只有 `pages: write` 與 `id-token: write`、`environment: github-pages`。另外以 job 輸出 `run_attempt: ${{ github.run_attempt }}`，並以 `on.workflow_call.outputs.run_attempt` 交給 Web CD，作用和 `deploy-component.yml` 的 deploy job 輸出相同：讓發版流程判斷是不是只重跑了 release。
- **來源條件**：兩個 job 的 `if` 都是四個來源條件，和其他 CD 的 job 逐字相同。
- **為什麼保留 `deploy-pages.yml` 這個檔名**：主 spec `web-legacy-redirects` 的「SPA fallback for direct URL entry on GitHub Pages」直接寫了 `deploy-pages.yml` 會複製 `404.html`，保留檔名就不必改那條需求；部署 Pages 的權限也和 Web CD 其他 job 分在不同檔案，比較容易審閱。
- **拿掉手動觸發（擁有者同意依此預設實作）**：手動執行會繞過版號關卡，讓沒有對應 tag 的內容上線。要重新部署時，改在 Web CD 那次 run 的頁面選「Re-run all jobs」（只重跑失敗的 job 會被拒絕，見下一個決策）；`infra/README.md` 寫明這個做法。
  - 重跑沿用原本那次執行的 workflow 檔：暫時性的失敗（網路、GitHub Pages 暫時不可用）可以直接重跑；接線錯誤（例如漏傳 secret）修好之後，重跑舊的 run 不會載入修正，要讓含修正的 commit 觸發新的 Web CD run。
- **替代方案**：
  - 把建置與部署直接寫成 `web-cd.yml` 的 job：不採用，理由是要改 `web-legacy-redirects` 的需求，而且部署權限會和發版權限混在同一個檔案。
  - 保留 `workflow_dispatch` 但限制只能部署已有 tag 的版本：不採用，多一條要看守的路徑，而重跑 Web CD 已經能涵蓋重新部署的需要。

### 部署 Pages 前確認版號關卡來自同一次執行

- **狀態**：PR #147 的審查（LKAIKit 與 code review）發現後於 2026-12-13 加入。
- **問題**：「Re-run failed jobs」不會重跑已成功的 job，那些 job 沿用上一次執行的輸出（GitHub 文件：「Jobs that aren't included keep their outputs from the previous attempt」）。run A 的 `version` 成功、`pages` 失敗，之後 run B 部署並發布了較新的網站；這時對 A 選「Re-run failed jobs」，`pages` 會沿用 A 第一次執行時 `skip == 'false'` 的判斷，把 A 的內容部署上去，覆蓋 B 的網站。`deploy-pages.yml` 建置前只確認 commit 位於 `main`，A 仍是 `main` 的祖先，擋不住。release 在同一次執行裡看到 `RUN_ATTEMPT` 等於 `DEPLOY_RUN_ATTEMPT`，可能還會替 A 的版號建立 tag。
- **做法**：
  - `version` job 多輸出 `run_attempt: ${{ github.run_attempt }}`（版號關卡是第幾次執行）。
  - `pages` job 以 `with` 把它傳給 `deploy-pages.yml` 的必填輸入 `version_run_attempt`。
  - `deploy-pages.yml` 的 build 與 deploy 兩個 job 的第一個步驟都是 Refuse a version check from an earlier attempt：`version_run_attempt` 不等於這次的 `github.run_attempt` 就以 `::error::` 失敗，要求改選「Re-run all jobs」，不建置、不部署。兩份腳本逐字相同；這一步不 checkout、只比較兩個數字，deploy job 仍不執行 repo 內的程式。
  - 兩個 job 都檢查，是因為只有 deploy 失敗時，「Re-run failed jobs」可能只重跑 deploy、沿用舊的 artifact。
- **結果**：要部署網站，版號關卡（tag 是否存在、版號是否為 `main` 宣告的版號、部署內容是否等於 `main`）一定是同一次執行的判斷。「Re-run all jobs」會重跑 `version`，A 的版號或內容已被 `main` 取代時在建置前失敗或略過。
- **只重跑 release**：`pages` 成功、只有 `release` 失敗時，「Re-run failed jobs」只重跑 release；`deploy_run_attempt` 取自 `pages` 這個呼叫 reusable workflow 的 job 的輸出，GitHub 文件沒有寫明重跑時一定拿得到。拿不到時 release-component.yml 的輸入檢查會失敗，不會建立 tag；文件因此對 Web CD 一律建議「Re-run all jobs」（會再部署一次相同的內容）。
- **artifact 名稱帶執行次數**：「Re-run all jobs」沿用同一個 run，build 會再上傳一次 Pages artifact；名稱都是預設的 `github-pages` 時，`actions/deploy-pages` 找到兩個同名 artifact 會失敗（「Multiple artifacts named "github-pages" were unexpectedly found for this workflow run」）。所以上傳的 `name` 與部署的 `artifact_name` 都是 `github-pages-${{ github.run_attempt }}`，每次執行只用自己上傳的那一份；看守測試確認兩邊相同、帶執行次數（PR #147 的 LKAIKit 審查發現，2026-12-13 加入）。
- **替代方案**：比照 `deploy-component.yml` 的 deploy job，在部署前重新比對版號與部署內容：不採用。deploy job 要 checkout 並執行比對腳本、`deploy-pages.yml` 要多收版號與部署內容等輸入，而同一次執行的版號關卡已經做了這些比對，只要拒絕沿用舊的結果就夠了。

### Web CD 的 job 結構：version → pages → release

- **`version` job**（沿用現在的 job 名稱，`ubuntu-latest`）：`permissions: contents: read`。輸出 `skip`、`tag`、`version`、`deploy_content_paths`、`run_attempt`（見「部署 Pages 前確認版號關卡來自同一次執行」）。
- **`pages` job**：`needs: version`，`if` 是四個來源條件加 `needs.version.outputs.skip == 'false'`。以 `uses: ./.github/workflows/deploy-pages.yml` 呼叫，`with` 只有 `version_run_attempt: ${{ needs.version.outputs.run_attempt }}`。job 授予巢狀 job 需要的最大權限：`contents: read`、`packages: read`、`pages: write`、`id-token: write`。以指名方式傳入建置要用的兩個 secret（`VITE_API_BASE_URL`、`VITE_API_STAGE`），不用 `secrets: inherit`。
- **`release` job**：`needs: [version, pages]`，`if` 同 `pages`。以 `uses: ./.github/workflows/release-component.yml` 呼叫，`permissions: contents: write`。傳入的值：

  | 輸入 | 值 |
  | --- | --- |
  | `component_name` | `Web` |
  | `tag` | `needs.version.outputs.tag` |
  | `version` | `needs.version.outputs.version` |
  | `tag_prefix` | `web-v` |
  | `release_notes_paths` | `apps/web` |
  | `version_file` | `apps/web/package.json` |
  | `version_format` | `package-json` |
  | `deploy_content_paths` | `needs.version.outputs.deploy_content_paths` |
  | `deploy_run_attempt` | `needs.pages.outputs.run_attempt` |

  另外指名傳入四個 `LKAI_*` secret。tag、Release 標題（`Web v<版號>`）與 Release Notes 的範圍都和現在的 Web CD 相同。
- **共用發版流程的輸入檢查**：Web 傳入的 `Web`、`web-v` 符合 Validate release inputs 的元件名稱與 tag 前綴規則；`version_format` 的允許清單加上 `package-json`（見決策「讀版號新增 package-json 方式」）。它不檢查的 `version_file`、`release_notes_paths`，Web CD 以字面值寫死，由 `web_cd_test.go` 逐值比對設計表。`release-component.yml` 檔頭與兩處 env 註解改成「格式由呼叫端負責：`deploy-component.yml` 由它的 build job 驗證，`web-cd.yml` 是寫死的字面值、由看守測試確認」。
- **workflow 層級**：`permissions: {}`；concurrency 和 Platform CD 同一個寫法，符合來源條件時 group 是 `web-cd`，不符合時是 `web-cd-skipped-<run_id>`，`cancel-in-progress: false`。
- **理由**：和 Backend CD、Platform CD 的形狀相同（呼叫端只決定觸發、來源條件、concurrency 與傳入的值），權限逐層縮小，tag 只在部署成功後建立。

### Web 的版號關卡逐字沿用 build job 的步驟

- **步驟**：`version` job 依序是：
  1. Checkout code（`head_sha`、`fetch-depth: 0`、`persist-credentials: false`）
  2. Verify commit is on main
  3. Declare deployed content（`id: inputs`，把 Web 的部署內容寫到輸出 `deploy_content_paths`）
  4. Extract version and check release tag（`id: version`）
  5. Cross-check web version with Node.js
  6. Verify deployed content matches main（未略過時）
  7. Report skipped release、Warn if main's version is unreleased、Warn if deployed content changed since the release tag（略過時）
- **哪些要逐字相同**：
  - 第 2、4、6、7 步的 `run` 腳本、`if`、`id` 與 env 的名稱都和 `deploy-component.yml` build job 的同名步驟逐字相同。
  - env 的值中，來自 `deploy-component.yml` 輸入（`inputs.*`）的那些在 Web CD 改成字面值：`VERSION_FILE: apps/web/package.json`、`VERSION_FORMAT: package-json`、`TAG_PREFIX: web-v`、`ON_TAG_EXISTS: skip`、`SKIP_NOTICE_PATHS: apps/web`。
  - 來自 `steps.*` 的值（例如 `steps.inputs.outputs.deploy_content_paths`、`steps.version.outputs.tag`）也逐字相同：Declare deployed content 的 id 刻意用 `inputs`，就是為了這一點。
- **看守測試**：比對兩個檔案的這些步驟，任何一邊改了另一邊沒改就失敗。
- **理由**：Web 改成「版號關卡之後才部署」以後，會遇到和其他三條線一樣的情況：
  - 同版號的較舊 commit 先建立 tag，較新的修正被略過，網站停在舊內容（#80 的情況）。
  - 沒有 bump 的修改不會上線，需要一個 warning 提醒要再 bump。
  同一套規則用同一份腳本，訊息與判斷才不會分岔。
- **替代方案**：
  - 只靠共用發版流程在建立 tag 前的比對、不在建置前比對：不採用。較舊的 commit 仍會先把舊內容部署上線，之後才失敗；建置前就比對，成本只是幾秒。
  - 把這些步驟抽成 Web 與 `deploy-component.yml` 共用的 reusable workflow：這次不採用。`deploy-component.yml` 的 build job 把版號關卡和映像建置放在同一個 job，要抽出就得把它拆成多個 job、重排 job 之間的輸出，而且 #132 正要改這些步驟。建議等 #132–#134 完成後再評估。在那之前，逐字相同的看守能確保兩份不分岔，這也是 `deploy-component.yml` 內部已經在用的做法（`TestDeployComponentWorkflowContentChecksAreIdentical`、`TestDeployComponentWorkflowReadVersionIsIdentical`）。

### Web 的部署內容

- **狀態**：擁有者同意依此預設實作（2026-12-13）。
- **內容**：Declare deployed content 輸出四行 git pathspec：

  ```
  apps/web
  :(exclude)apps/web/src/__tests__
  :(exclude)apps/web/CLAUDE.md
  :(exclude)apps/web/.env.example
  ```

- **依據**：`apps/web/vite.config.ts` 的測試設定只收 `src/__tests__/**/*.test.{ts,tsx}`，setup 檔也在 `src/__tests__`；以 `git ls-files apps/web/src` 確認，所有測試檔都在 `src/__tests__` 底下。`CLAUDE.md` 與 `.env.example` 不會進到建置結果。
- **刻意留在部署內容裡的檔案**：
  - `vite.config.ts`、`package.json`、`pnpm-lock.yaml`、`.npmrc`、`.node-version`、`tsconfig.json`、`leokit-scope-plugin.ts`、`index.html`、`public/`、`src/` 都會影響建置結果，所以都算部署內容。
  - 只改 `vite.config.ts` 裡的測試設定也會被當成部署內容的變更。這是保守的取捨：漏算會讓修正永遠不上線，多算只會多一次提醒。
- **不在比對範圍內的建置輸入**：`VITE_API_BASE_URL`、`VITE_API_STAGE` 是 secret，不在 repo 裡，比對不到；改了 secret 要靠重新發版才會生效，`infra/README.md` 寫明。
- **建置前確認兩個 API 設定都有值**：`workflow_call` 的 `required: true` 只確認呼叫端有傳入名稱，repo 的 secret 沒有設定或改名時傳入空字串。改成版號關卡之後，這樣建好的網站會部署並建立 tag，補設 secret 後重跑又因 tag 已存在而略過，只能再 bump。所以 `deploy-pages.yml` 的 build job 在安裝套件之前以 `Require API settings` 步驟確認兩者都有值（只有空白字元也算沒有），缺少就失敗、只列缺少的名稱，不輸出值；看守測試以 bash 實際執行確認（PR #147 的 LKAIKit 審查連續三輪提出，2026-12-13 加入）。
- **Release Notes 與略過說明的路徑**：Release Notes 仍涵蓋整個 `apps/web`（和現在相同），略過說明的路徑也是 `apps/web`。

### 讀版號新增 package-json 方式，並以 Node.js 交叉比對

- **`read_version` 的新分支**：`package-json`，以 `sed -n 's/^  "version": "\([^"]*\)",\{0,1\}$/\1/p'` 讀頂層、縮排兩個空白的 `version`。
  - 巢狀物件裡的 `version` 縮排更深，讀不到。
  - 讀到多行時，呼叫端的三段版號檢查會失敗。
  - 這個寫法 macOS 內建的 BSD sed 也支援。
- **所有 `read_version` 一起改**：包括 `deploy-component.yml` 的 build、deploy 兩份、略過時的提醒步驟，以及 `release-component.yml` 的那份。四份逐字相同的看守因此維持成立。
- **允許的讀法清單**：
  - `release-component.yml` 的 Validate release inputs 允許 `package-json`。
  - `deploy-component.yml` 的 Validate inputs 仍只允許 `pyproject` 與 `plain-text`，因為 Web 不呼叫它。`package-json` 分支在那裡雖然不會被走到，仍保留以維持逐字相同。
- **Cross-check web version with Node.js**：Web CD 的 `version` job 在 Extract version 之後以 `node -e` 讀同一個檔案的 `version`。和 sed 讀到的不同就以 `::error::` 失敗，列出兩個值與檔名，不建置也不部署。`ubuntu-latest` 內建 Node.js，這一步不安裝任何套件，也不執行 repo 裡的程式。
- **理由**：
  - release 在 macOS runner 執行，沒有保證可用的 Node.js，所以共用的讀法用 sed。
  - Prettier 格式化的 `package.json` 頂層鍵固定縮排兩個空白，但 sed 讀 JSON 仍有誤讀的可能，所以在有 Node.js 的地方交叉比對一次。這個方向和 #81 打算為 `pyproject.toml` 補上的 `tomllib` 比對一致。

### Node 與 pnpm 的版本只寫一處

- **狀態**：擁有者同意依此預設實作（2026-12-13）。
- **Node**：新增 `apps/web/.node-version`，內容是 `26`。`web-ci.yml` 的兩個 job 與 `deploy-pages.yml` 的 build job 改用 `node-version-file: apps/web/.node-version`，不再寫 `node-version`。
- **pnpm**：`apps/web/package.json` 新增 `"packageManager": "pnpm@10.<minor>.<patch>"`，取實作當下 pnpm 10 最新的修補版，記在任務備註。三個 `pnpm/action-setup` 步驟移除 `version: 10`，改以 `package_json_file: apps/web/package.json` 讀這個欄位。
  - 實作時先以 pnpm/action-setup 的 README 確認 v5 支援這個輸入。不支援時改由一個步驟讀出版號再傳入 `version`，版號仍只寫在 `package.json`。
- **快取的設定不變**：
  - `web-ci.yml` 的 format-autofix 已明寫 `package-manager-cache: false`，其餘 setup-node 步驟都明寫 `cache: pnpm`，加上 `packageManager` 不會悄悄改變快取行為。
  - 註解「apps/web/package.json 沒有 packageManager 欄位」改成說明現在有這個欄位、為什麼仍明寫關閉。
- **看守測試**：所有 workflow 的 setup-node 與 pnpm/action-setup 步驟都不能寫死 Node 或 pnpm 的版本，`github-scripts-test.yml` 例外（理由見 Non-Goals）。另外檢查 `.node-version` 與 `packageManager` 的格式。
- **替代方案**：
  - 寫在 `package.json` 的 `engines.node`：不採用。setup-node 讀 `package.json` 時的欄位優先順序和 `engines` 的語意（範圍而非版本）容易誤會，`.node-version` 只有一個值，最直接。
  - 繼續寫在 workflow，由測試確認三處相同：不採用，issue #63 要求的是只寫一處。

### 跨線看守：Web 這一列補齊，Pages 只屬於 Web

- **補齊的欄位**：`release_lines_test.go` 的 Web 這一列改用和其他三列相同的 `callerReleaseLine`，從 `web-cd.yml` 的 `release` job 的 `with` 與 workflow 層級的 concurrency 讀出：`component_name`（`Web`）、`version_file`、`tag_prefix`、concurrency group（`web-cd`）、Release Notes 路徑（`apps/web`），CI 檔名是 `web-ci.yml`，另外列入只屬於 Web 的樣本路徑（例如 `apps/web/src/App.tsx`）。區域、stacks、建置目錄、Dockerfile、ECR 這些欄位留空，因為 Web 不碰 AWS。
- **完整性測試跟著改**：`TestReleaseLinesTableIsComplete` 目前只要求 Web 有 tag 前綴。改成要求 Web 的呼叫端檔名、元件名稱、版號檔、tag 前綴、concurrency group、Release Notes 路徑、CI 路徑與樣本路徑都有值，區域、stacks、建置目錄、Dockerfile、ECR repository 都是空的；這樣讀取失敗讓欄位變空時，規則不會悄悄略過 Web。
- **新增的規則**：整個 `.github/workflows/` 只有 `deploy-pages.yml` 使用 `actions/deploy-pages`；`pages: write` 只能出現在 `deploy-pages.yml` 的 job，以及 `web-cd.yml` 裡以 `uses` 呼叫它的 job（呼叫端 job 必須授予巢狀 job 需要的權限，見「Web CD 的 job 結構」），任何 workflow 層級的授予與 `write-all` 都不接受；而且只有 `web-cd.yml` 呼叫 `deploy-pages.yml`。（任務 1.5 實作時發現原本「只有它的 job 宣告」和 pages job 的權限矛盾，於 2026-12-13 補上呼叫端 job。）
- **Web CI 的觸發路徑**：確認 Web CI 的 `push` 路徑涵蓋 Web 的每一行部署內容（比照 `TestPlatformCIReachesEveryReleasePath`），否則改了部署內容卻不會觸發 Web CD。

### bump Web 的 patch 版號

- **狀態**：擁有者同意依此預設實作（2026-12-13）。
- **做法**：`apps/web/package.json` 從 `1.8.1` 升到 `1.8.2`。
- **理由**：
  - 這次改了 `package.json`（`packageManager`），它屬於部署內容；不 bump 的話，合併後的 Web CD 會略過並輸出「部署內容在 tag 之後有變更」的 warning。
  - 依 `CLAUDE.md`，開發者工具類的改動是 patch。
  - 合併後的第一個 Web CD run 會實際走過 version → pages → release 的新流程，同時是 `release-component.yml` 第一次實際執行，可以立刻確認。
- **替代方案**：不 bump、把 `packageManager` 留給下一次 Web 發版。不採用：這樣新流程要等到下一次 Web 發版才第一次執行，出問題時離這次修改已經很遠。

## Implementation Contract

**可觀察的行為：**

- push 到 `main` 不再觸發任何部署 GitHub Pages 的 workflow run。Actions 頁面上「Deploy Pages」不再以獨立的 workflow 出現，只以 Web CD 的 `pages` job 出現。
- Web CI 成功、版號沒有 tag 時，Web CD 依序執行 `version`、`pages`（建置並部署 GitHub Pages）、`release`（建立 `web-v<版號>` tag 與 Release「Web v<版號>」）。`pages` 失敗時 `release` 不執行。
- 版號已有 tag 時，Web CD 成功結束，`pages` 與 `release` 都被略過。網站內容不變，並輸出：
  - 略過的 notice，註明 `apps/web` 自該 tag 以來有沒有變更。
  - 有部署內容變更時，一個 warning，列出檔案並要求再 bump。
  - main 宣告的版號沒有 tag 時，一個 warning。
- 同版號的較新 commit 改了部署內容時：
  - 較舊 commit 的 run 在建置前失敗，錯誤列出不同的檔案。
  - 部署期間才合併的，較舊 commit 的 run 在建立 tag 前失敗。
  - 兩種情況都不建立 tag，由較新 commit 的 run 部署並建立 tag。訊息與其他三條線相同。
- `apps/web/package.json` 的頂層 `version` 讀不到、不是三段，或 sed 與 Node.js 讀到的值不同時，`version` job 在建置前失敗。
- 只重跑失敗的 job、沿用較早一次執行的版號關卡時，`deploy-pages.yml` 在建置與部署前失敗，要求改選「Re-run all jobs」，網站與 tag 都不變。
- 失敗與 warning 的訊息不印出 secret 的值。

**介面：**

- `deploy-pages.yml`：`on: workflow_call`。inputs 只有必填的 `version_run_attempt`（版號關卡是第幾次執行）；secrets 是 `VITE_API_BASE_URL`、`VITE_API_STAGE`；outputs 是 `run_attempt`。
- `release-component.yml`：`version_format` 允許 `package-json`。

**驗收：**

- 看守測試：
  - Deploy Pages 的介面、觸發、權限、來源條件與步驟（新的 `deploy_pages_test.go`）。
  - Web CD 的 job 結構、權限、concurrency、傳入的值，以及版號關卡和 `deploy-component.yml` 逐字相同（改寫後的 `web_cd_test.go`）。
  - `read_version` 的 `package-json` 分支對 spec 範例表四種情況的行為（行為測試，放在 `deploy_component_test.go` 讀版號的測試旁）。
  - Web CI 的觸發路徑與工具版本（`web_ci_test.go`）。
  - 發版線表的 Web 列與 Pages 專屬規則（`release_lines_test.go`）。
- 在 devcontainer `boring_dijkstra` 內，`infra/contract` 的 `gofmt`、`go vet`、`go test -race -count=1 ./...` 通過；主機上 `actionlint` 沒有錯誤。
- 在 devcontainer 內，`apps/web` 以 `pnpm install --frozen-lockfile`、`pnpm test`、`pnpm build` 通過。

**範圍：**

- **範圍內**：
  - workflow：`web-cd.yml`、`deploy-pages.yml`、`web-ci.yml`、`deploy-component.yml`（只有 `read_version` 的分支與它的註解）、`release-component.yml`（`read_version`、允許的讀法，以及「格式由呼叫端負責」的註解）
  - Web 的版號與工具版本檔：`apps/web/package.json`、`apps/web/.node-version`
  - `infra/contract/workflows` 的測試
  - 文件：`infra/README.md`、`CLAUDE.md`、`README.md`、`apps/web/CLAUDE.md`
  - 主 spec `openspec/specs/delivery-pipelines/spec.md` 的 `@trace`（封存時，tasks 5.2）
- **範圍外**：Web 的程式與建置設定、其他三條線的部署行為、#81、#132–#134、#139。

## Risks / Trade-offs

- [任何 Web 修改都要 bump 才會上線] → 這是 #63 選定的代價。略過時的 warning 會列出還沒部署的檔案。`CLAUDE.md` 的版號表與 `apps/web/CLAUDE.md` 的發版流程都寫明。
- [版號關卡的步驟在兩個檔案各有一份] → 逐字相同的看守測試擋下只改一邊的修改。#132 改這些步驟時，必須連 `web-cd.yml` 一起改。抽成共用 workflow 列為 #132–#134 之後的評估項目。
- [共用發版流程的錯誤訊息寫的是「更新 stack」] → 「只重跑 release」失敗時的訊息要求確認「哪個 run 最後更新了 stack」，對 Web 來說是「最後部署了網站」。這次不改共用訊息（會改變三條後端線的訊息），在 `infra/README.md` 的 Web CD 段落說明對應關係。
- [合併後的第一個 Web CD run 失敗] → 網站在 `pages` 成功之前維持原本的內容，失敗不會讓網站下線：
  - 暫時性的原因：
    - `pages` 之前失敗：排除原因後以「Re-run all jobs」重跑（「Re-run failed jobs」會被 `deploy-pages.yml` 拒絕）。
    - `release` 失敗：網站已是 `1.8.2`，只少 tag，排除原因後以「Re-run all jobs」重跑（會再部署一次相同的內容，再建立 tag）。
  - 接線錯誤（這個 change 寫錯的 workflow）：重跑會沿用原本那次執行的 workflow 檔、不會載入修正。Web CI 只在 `apps/web/**` 或 `web-ci.yml` 變動時執行，只改 workflow 的修正合併後不會觸發 Web CD；所以修正的 PR 要一併放進會觸發 Web CI 的變動（例如改到 `apps/web` 底下的檔案），或等下一個這樣的 commit 合併。那個 commit 的 Web CD run 會載入修正；`1.8.2` 還沒有 tag，所以它照常通過版號關卡、部署並建立 tag，不必再 bump。（任務 3.1 撰寫文件時發現原本少了「要觸發 Web CI」這個條件，於 2026-12-13 補上。）`release` 失敗時網站已是 `1.8.2`，新 run 會以修正 commit 再部署一次相同的網站內容，tag 建在修正 commit 上。
- [`packageManager` 讓本機的 pnpm 自動切換版本] → pnpm 10 看到 `packageManager` 時會切換到指定版本，需要網路。`apps/web/CLAUDE.md` 寫明；devcontainer 內實測 `pnpm install --frozen-lockfile` 通過才算完成。
- [和 #139 修改同一條需求] → #139 要修正「Release workflows deploy only the latest content of a version」的措辭，這個 change 的 delta spec 也以 MODIFIED 改寫同一條需求（以 2026-12-13 main 的文字為底）。#139 若先合併，這個 change 封存前要以 `/spectra-ingest` 把 MODIFIED 區塊換成 #139 之後的文字再加上 Web 的內容（tasks 5.1）。
- [主 spec 的追溯清單過時] → 封存時處理（tasks 5.2）：這個 change 沒修改的「Backend CD deploys production through CloudFormation」、「Platform CD deploys the shared infrastructure through CloudFormation」直接補上 01 的測試檔與 `release-component.yml`；以 MODIFIED 改寫的兩條在封存覆蓋 `@trace` 之後，和封存前的清單取聯集再補。對應關係依各測試檔的 `spectra-scenario` 註解。
- [合併前由 push 觸發的 Deploy Pages run 仍可重跑] → 合併前的獨立 Deploy Pages run 沿用舊的 workflow 檔，重跑時不經過版號關卡、用舊的 concurrency group `pages`，會把舊內容部署上去，而重跑新的 Web CD 又會因 tag 已存在而略過。切換後不要重跑合併前的 Deploy Pages run；誤重跑時網站會倒退，要 bump 新的修補版重新部署。`infra/README.md` 的 Web CD 一節寫明。
- [tag 已推送但 Release 沒有建立] → 共用的 `create-release` 先推送 tag 再建立 Release，兩步之間失敗時，重跑會因 tag 已存在而略過，不會補上 Release。這不是 Web 才有的情況，但 Web CD 的重跑做法是「Re-run all jobs」，`infra/README.md` 的 Web CD 一節分開寫「沒有 tag」與「已有 tag、缺 Release」的處理：後者先確認遠端 tag 指向已部署的 commit，再以 `gh release create <tag> --verify-tag` 補建 Release，不重新部署、不移動 tag。
- [第一次部署前網站上可能有尚未發版的修改] → 現在網站由每次 push 部署，可能包含 `web-v1.8.1` 之後沒有 bump 的修改。這些修改已經在線上，`1.8.2` 會把它們一起納入 tag，不會讓網站倒退。

## Migration Plan

1. `01-share-release-workflow` 已由 #146 合併（`af253ef`）。這個 change 的分支 `ci/align-web-delivery-pipeline` 從 #144 合併後的 main（`abdfb10`）建立。
2. 依 tasks 先寫看守測試（確認失敗），再改 workflow、工具版本與版號，最後更新文件。
3. 合併後觀察合併 commit 的 Web CI → Web CD，確認 `pages` 部署成功、`web-v1.8.2` 與 Release 建在合併 commit 上，而且沒有獨立的 Deploy Pages run（tasks 4.1）。合併之前先確認沒有排隊、等待或執行中的 Deploy Pages run（舊的 concurrency group 是 `pages`，不和 `web-cd` 互斥，還在進行的舊 run 可能在新流程之後才部署舊內容）；合併之後不要重跑合併前由 push 觸發的 Deploy Pages run（見 Risks）。

**回復方式**：revert 這個 PR 之後，`deploy-pages.yml` 恢復 push 觸發，下一次 `apps/web` 的 push 會照舊部署。`web-v1.8.2` tag 保留，它就是當時線上的版本。

## Open Questions

（無。原本請擁有者確認的四項預設，擁有者已於 2026-12-13 同意依此實作：
1. Web 套用部署內容比對，但 `pages` 部署前不再比對；
2. 拿掉 Deploy Pages 的手動觸發；
3. Web 部署內容的範圍；
4. Node 寫在 `.node-version`、pnpm 寫在 `packageManager`，並在這個 change bump `1.8.2`。）
