## Context

- `.github/workflows/deploy-component.yml` 是 Backend CD、Backend Go CD、Platform CD 共用的 reusable workflow，有 build、deploy、release 三個 job。
- release job 在 macOS runner（`xcode-27`）執行，依序做這些事：
  1. 確認 commit 位於 main
  2. 整理自上一個 tag 以來的 commit
  3. 以本地 composite action `generate-release-notes` 撰寫 Release Notes
  4. 建立 tag 之前比對部署內容（Verify deployed content still matches main before release，#80 加入）
  5. 以 `create-release` 建立 tag 與 Release
- release job 從 deploy job 讀 `tag`、`version`、`deploy_content_paths`、`run_attempt` 四個輸出，從 workflow 輸入讀 `component_name`、`tag_prefix`、`release_notes_paths`、`version_file`、`version_format`。
- `web-cd.yml` 有自己的 release job，只有 Verify commit is on main、整理 commit、撰寫 Release Notes 與建立 Release，沒有部署內容比對。
- 測試方面：
  - `deploy-component.yml` 的測試都還在 `infra/contract/workflows/backend_cd_test.go`。
  - 行為測試 `content_check_behavior_test.go` 以 `loadBackendCD` 從 `deploy-component.yml` 的 release job 取出比對腳本執行。
  - `platform_cd_test.go` 的 `TestPlatformCDReleasesOnlyAfterStackUpdate` 與 `backend_go_cd_test.go` 的 `TestBackendGoCDReleasesOnlyAfterStackUpdate` 也讀 release job。
- 跨線看守的現況：
  - `TestPlatformCDIsIndependentFromOtherReleaseLines` 逐對比對平台和兩條函式線，並檢查四個 tag 前綴（含 `webTagPrefix`）互不為開頭。
  - `TestBackendGoCDIsIndependentFromBackendCD` 比對兩條函式線。
  - `TestBackendCDCallersPassSameRegion` 比對三個區域。
  - concurrency group 各自由 `TestPlatformCDConcurrencyGroupIsIndependent`、`TestBackendGoCDConcurrencyGroupIsIndependent` 檢查。

這個 change 是後續 `02-align-web-delivery-pipeline` 的前置：Web CD 要改用同一份發版流程，並加入同一張發版線表。

## Goals / Non-Goals

**Goals:**

- 發版流程（release job）只有一份，放在 `release-component.yml`，`deploy-component.yml` 與之後的 Web CD 都呼叫它。
- `deploy-component.yml` 的測試放在以它命名的測試檔，release 的測試放在以 `release-component.yml` 命名的測試檔。
- 跨線規則對一張發版線表檢查，新增一條線只要在表裡加一列。

**Non-Goals:**

- 不改變任何發版行為（見 Implementation Contract 的「不變的行為」）。
- 不抽 build job 的版號關卡、不改 Web、不處理工具版本與格式自動修正、不併入 #81、#132–#134（理由與檔案重疊見 proposal 的 Non-Goals）。

## Decisions

### 以巢狀 reusable workflow 共用 release job

- **做法**：新增 `.github/workflows/release-component.yml`（`on: workflow_call`），裡面只有一個 job `release`，步驟與 runner 都和現在的 release job 相同。`deploy-component.yml` 的 `release` job 改成 job 層級的 `uses: ./.github/workflows/release-component.yml`。
- **理由**：
  - `deploy-component.yml` 的檔頭已說明為什麼用 reusable workflow 而不是本地 composite action：以 `./` 呼叫的 reusable workflow 和呼叫它的 workflow 來自同一個 commit，也就是 main 的最新 commit；composite action 則會從 job checkout 的目錄載入被部署 commit 的版本。巢狀呼叫維持這個性質，建立 tag 前的比對仍然來自 main。
  - release job 已經是獨立的 job，只依賴 deploy job 的輸出，整個搬出去不用重排其他 job。
- **替代方案**：
  - 把 release 的步驟寫成 composite action：不採用，比對邏輯會改從被部署的 commit 載入。
  - 讓 Web CD 直接呼叫 `deploy-component.yml`：不採用，它的 deploy job 一定要 AWS 憑證、`stacks` 與帳號 ID。
- **巢狀層數**：最深是「呼叫端 → `deploy-component.yml` → `release-component.yml`」三層。GitHub 文件（Reusing workflow configurations）寫明巢狀 reusable workflow 最多 10 層（PR #146 的 `/spectra-review` 查證），不受影響。

### release-component.yml 的介面

- **輸入**（都是 `type: string`、`required: true`）：
  - 原本 workflow 輸入：`component_name`、`tag_prefix`、`release_notes_paths`、`version_file`、`version_format`
  - 原本 deploy job 的輸出：`tag`、`version`、`deploy_content_paths`、`deploy_run_attempt`（原本的 `needs.deploy.outputs.run_attempt`）
- **secrets**：四個 `LKAI_*`，都是 `required: false`，和現在 `deploy-component.yml` 的宣告相同。呼叫端以指名方式傳入，不用 `secrets: inherit`。
- **權限**：workflow 層級 `permissions: {}`，job 層級 `contents: write`。`deploy-component.yml` 呼叫它的 job 也授予 `contents: write`，權限沿呼叫鏈只能維持或縮小。
- **來源條件**：job 的 `if` 保留四個來源條件，和 build、deploy 的 `if` 逐字相同。檔頭「修改來源條件時三個 job 的 if 必須一起改」的說明改成涵蓋這個檔案。
- **Validate release inputs（新步驟）**：放在 checkout 之前，只用 bash 3.2 的語法。任一條不符就以 `::error::` 說明是哪個輸入、在動到任何 tag 之前失敗：
  - `component_name` 是英文字母開頭、只有英數字與空白，`tag_prefix` 是小寫英文字母開頭、只有小寫英數字與連字號、以 `-v` 結尾（兩條規則和 `deploy-component.yml` 的 build job 相同：兩者會進到找上一個 tag 的萬用比對與建立 tag、Release 的指令裡，空字串的前綴會比對到所有元件的 tag；PR #146 的 `/code-review high` 指出後補上）
  - `version` 是 `X.Y.Z` 三段數字
  - `tag` 等於 `tag_prefix` 加 `version`
  - `version_format` 是 `pyproject` 或 `plain-text`（02 會再加 `package-json`）
  - `deploy_content_paths` 至少有一行非空白
  - `deploy_run_attempt` 是正整數
- **為什麼要驗證**：輸入現在跨越 reusable workflow 的邊界，而且之後有兩個呼叫端；目前的格式只由 `deploy-component.yml` 的 build job 驗證過，Web CD 不經過那裡。
- **錯誤訊息**：不印出輸入的原始值，只列名稱，比照 #81 的遮蔽方向。

### deploy-component.yml 的測試整檔搬移，名稱不變

- **做法**：
  - 名稱以 `TestDeployComponentWorkflow` 開頭的測試，以及只檢查 `deploy-component.yml` 內部步驟的 `TestBackendCD*` 測試，都搬到 `deploy_component_test.go`。例如 `TestBackendCDBuildJobBuildsAndSavesImage`、`TestBackendCDDeployJobRunsNoRepositoryCode`、`TestBackendCDUpdatesProductionStacksInOrder`，它們讀的是 `backendDeployWorkflowFile`。
  - 測試函式名稱、斷言與共用常數都不改，只改放的位置。`backendDeployWorkflowFile` 等只給共用 workflow 用的常數跟著搬。
  - `backend_cd_test.go` 只留下讀 `backend-cd.yml`（`backendCDFile`）的測試，以及兩邊都用到的常數。
- **理由**：搬移和改寫分開，review 時能以 `go test -list` 的名稱清單確認一個測試都沒少。改名會讓 `git log --follow` 與既有文件裡的測試名稱失效。
- **替代方案**：順便把 `TestBackendCD*` 改名為 `TestDeployComponent*`。不採用：名稱的意義（這項保護源自 Backend CD）在檔頭說明即可，改名留給之後有需要時再做。

### release 的測試獨立成 release_component_test.go

- **搬過去的測試**：
  - `TestDeployComponentWorkflowReleaseContentCheckPlacement`、`...UsesBash32Syntax`、`...ReadsVersionTwice`
  - `TestBackendCDReleasesOnlyAfterDeploy`、`TestBackendCDReleaseNotesCoverDeployedPaths`
  - 以及其他讀 release job 步驟的斷言
- **斷言的修改**：
  - 「release 依賴 deploy」改成檢查 `deploy-component.yml` 的 `release` job：`needs: deploy`、`uses: ./.github/workflows/release-component.yml`、`with` 的每個值正好對應 deploy job 的輸出與 workflow 輸入、四個 secret 指名傳入、`permissions` 只有 `contents: write`。
  - 「步驟順序與比對腳本」改成檢查 `release-component.yml`。
- **行為測試**：`content_check_behavior_test.go` 的 `loadContentReleaseVerifyStep` 改從 `release-component.yml` 取步驟。`DEPLOY_RUN_ATTEMPT` 的來源從 `needs.deploy.outputs.run_attempt` 改成 `inputs.deploy_run_attempt`，腳本本身逐字不變。
- **版號讀法的一致性**：「`read_version` 在四個步驟逐字相同」的看守（`TestDeployComponentWorkflowReadVersionIsIdentical`）改成跨檔案比對，`release-component.yml` 那一份也要相同。

### 跨線規則改成對發版線表逐對檢查

- **發版線表**：新增 `release_lines_test.go`，定義 `releaseLines()`，每列一條發版線，欄位如下：
  - 名稱
  - 呼叫端 workflow 檔名
  - `component_name`、`version_file`、`tag_prefix`
  - concurrency group（符合來源條件時的值），以及 group 的完整運算式（檢查不合格 run 那段也沒有借用別條線的 group）
  - 區域（沒有 AWS 的線留空）
  - stacks（模板、參數檔、映像參數）
  - 建置目錄、Dockerfile 與 ECR repository（沒有映像的線留空）
  - Release Notes 路徑
  - CI workflow 檔名、從它讀出的 push 觸發路徑，以及「只屬於這條線」的樣本路徑
- **欄位比最初規劃多三個**：group 的完整運算式、Dockerfile、CI 的 push 觸發路徑。前兩個是為了保住舊測試的斷言（運算式不借用別條線的 group、Python 與 Go 的 Dockerfile 不同）；第三個讓第 8 條規則只讀表格，反例才能餵任意的表。
- **各列的資料來源**：Backend、Backend Go、Platform 三列從各自的呼叫端輸入讀出，不另外寫死。Web 這一列在這個 change 只有 `tag_prefix`（沿用 `webTagPrefix`），其他欄位留空；02 再補齊。
- **逐對檢查的規則**（欄位為空就略過那條規則）：
  1. `component_name`、`version_file`、`tag_prefix` 互不相同
  2. tag 前綴互不為開頭
  3. concurrency group 互不相同，任一條線的 group 運算式都不含另一條線的 group
  4. 有區域的線區域都相同
  5. stack 名稱、模板、參數檔互不重複，映像參數名稱不重複
  6. 建置目錄互不包含，Dockerfile 與 ECR repository 互不相同
  7. Release Notes 路徑互不包含
  8. 只屬於一條線的樣本路徑不觸發另一條線的 CI（push）
- **移除的舊斷言**：
  - `TestPlatformCDIsIndependentFromOtherReleaseLines`、`TestBackendGoCDIsIndependentFromBackendCD`、`TestBackendCDCallersPassSameRegion` 刪除。
  - 兩個 `...ConcurrencyGroupIsIndependent` 只刪除「和別條線不同」的比對，保留各自檢查 group 寫法的部分。
- **防止漏規則**：tasks 2.1 要逐條列出每個被移除的斷言對應到表格的哪條規則。表格測試另外以「故意放入重複值」的反例確認每條規則都會失敗。
- **理由**：歸檔的 change `04-add-platform-release-line` 的「後續事項」已排定這件事，理由是加入 Web 時不必再寫一份。

### 不 bump 版號

- 只改 workflow 與測試，三條線的元件原始碼都沒動。依 `CLAUDE.md` 與既有決策（`lkai-codex-fallback` / 只調整 workflow，不升版），三條線的版號都不變。
- 合併後三條 CD 都會略過，巢狀呼叫要等任何一條線下一次 bump 才實際執行（風險見下方）。

## Implementation Contract

**不變的行為（capability-level observable behavior is unchanged）：**

- 三條線建立的 tag 名稱（`<前綴><版號>`）、Release 標題（`<component_name> v<版號>`）、Release Notes 涵蓋的路徑都和現在相同。
- release 仍在 deploy 成功之後才執行。版號已發布而略過時，deploy 不執行，release 也不執行。
- 建立 tag 前的比對：腳本逐字不變，`::error::` 與 `::warning::` 的訊息逐字不變，在「同一次執行」與「只重跑 release」時的判斷也不變。
- `Re-run failed jobs` 只重跑 release 時，`github.run_attempt` 仍是整個 run 的執行次數，`deploy_run_attempt` 仍是部署那次的執行次數，所以「只重跑 release」的判斷不變。

**新的可觀察結果：**

- `release-component.yml` 只接受 `workflow_call`，不會被其他事件觸發。
- 呼叫端傳入不合格式的輸入時，Validate release inputs 失敗，訊息列出輸入名稱、不含原始值，而且不執行後面任何步驟（不 checkout、不建立 tag）。
- 下列名稱清單和搬移前的 `backend_cd_test.go` 相比，只多出新測試，沒有少任何一個：
  - `go test ./workflows -list '.*'`（在 `infra/contract` 執行）
  - `deploy_component_test.go`、`release_component_test.go`、`release_lines_test.go`、`backend_cd_test.go` 四個檔案的測試名稱合計
- 在 devcontainer `boring_dijkstra` 內，`infra/contract` 的 `gofmt -l .` 沒有輸出、`go vet ./...` 通過、`go test -race -count=1 ./...` 通過。
- `actionlint` 對 `.github/workflows/` 沒有錯誤。actionlint 會檢查本地 reusable workflow 呼叫的輸入與 secret 名稱。

**範圍：** 只改 `.github/workflows/deploy-component.yml`、新增 `.github/workflows/release-component.yml`、`infra/contract/workflows/` 的測試檔，以及 `infra/README.md`、`CLAUDE.md` 的相關段落。`backend-cd.yml`、`backend-go-cd.yml`、`platform-cd.yml` 只改註解：`aws_region` 旁那行指向已刪除測試 `TestBackendCDCallersPassSameRegion` 的說明改成指向 `release_lines_test.go` 的發版線表，檔頭「步驟與保護措施都在 deploy-component.yml」改成同時提到 `release-component.yml`，行為不變；`web-cd.yml` 不改。根目錄 `README.md` 與 `apps/backend/README.md` 描述 release 位置的句子一併更新。

## Risks / Trade-offs

- [巢狀呼叫的設定錯誤（例如漏傳 secret 或輸入名稱打錯）要等下一次真正發版才會出現] → 三道防線：
  - actionlint 檢查本地 reusable workflow 呼叫的輸入與 secret 名稱。
  - 合約測試逐一比對 `with` 與 `secrets`。
  - Validate release inputs 在動到 tag 前失敗。
  若真的失敗，正式環境已是新版、只少 tag。暫時性的原因排除後以 `Re-run failed jobs` 重跑 release 即可（和現在 release 失敗的復原方式相同）；若是接線錯誤，重跑會沿用原本那次執行的 workflow 檔、不會載入修正，要讓含修正的 commit 觸發新的 run，或依 `infra/README.md` 的手動補發步驟補建 tag 與 Release（PR #146 的 LKAIKit 審查指出）。`02-align-web-delivery-pipeline` 會 bump Web 版號，屆時 Web CD 會直接呼叫 `release-component.yml`，是第一次實際執行。
- [GitHub Actions 畫面上的 job 名稱多一層] → 只影響閱讀，`infra/README.md` 說明新的名稱。CD 不是合併 PR 的必要檢查。
- [搬移大量測試時漏搬或重複] → 以 `go test -list` 的名稱清單比對，搬移與改寫拆在不同任務。
- [和 #81、#132–#134 改到同一批檔案] → proposal 已建議它們排在這個 change 之後。

## Migration Plan

1. 先搬測試（純搬移），確認名稱清單不變。
2. 寫 `release-component.yml` 的看守測試，確認失敗之後再新增 workflow，並把 `deploy-component.yml` 的 release job 改成呼叫它。
3. 改寫跨線看守為發版線表。
4. 更新文件與完整檢查。

**回復方式**：revert 這個 PR。合併後不會觸發任何部署（三條線都略過），revert 也不需要任何 AWS 操作。

## Open Questions

（無；需要擁有者確認的預設只有「不 bump 版號」，已寫在 Decisions，擁有者若希望合併後立刻驗證巢狀呼叫，可以改為在這個 PR 一併 bump 一條線的 patch 版號。）
