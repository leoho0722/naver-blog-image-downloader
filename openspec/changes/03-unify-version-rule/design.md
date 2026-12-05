## Context

兩個後端共用 `.github/workflows/deploy-backend-component.yml` 部署，版號對應的 tag 已存在時怎麼處理由呼叫端的輸入 `on_tag_exists` 決定：

- Backend Go CD 傳 `skip`，並以 `skip_notice_paths` 指定三個路徑：不建置、不部署、不發版，只輸出 notice，逐一列出各路徑自上一個 tag 以來有沒有變更。
- Backend CD 傳 `fail`，版號沒 bump 的合併一律失敗。這個規則來自 01-manage-all-environments-with-cloudformation 的決策「Backend CD 改用 CloudFormation 部署」，當時沿用根目錄 `CLAUDE.md` 版號表的 Fail。

為了不讓「只改一致性檢查或測試環境參數檔」的合併觸發必定失敗的 Backend CD，同一個 change 的決策「一致性檢查的位置與 CI 分工」把 Backend CI 的 `push` 路徑縮成 `pull_request` 的子集。結果是 main 上的 Backend CI 不一定跑過 PR 上跑過的檢查，而 `push` 仍含 `backend-ci.yml` 本身，只改 CI 檔也得 bump Python 版號並重新部署正式環境。看守測試 `TestBackendCITriggerPaths` 與 `backendCallerInputs` 目前把這兩件事固定下來。

「後端與 CI/CD 對齊計畫」（2026-12-04 定案）把三條線的版號規則統一為「略過並列出未部署的變更」，排在 CI/CD 第一批的第 2 個 change，並同時建立 `delivery-pipelines` spec。第 1 個 change（01-align-backend-ci）的 Non-Goals 已寫明版號規則與 Backend CI 的觸發路徑留給這個 change。第 3 個 change「平台發版線」會再修改共用部署 workflow，排在這個 change 之後。

## Goals / Non-Goals

**Goals:**

- Backend CD 在版號已發布時略過並列出未部署的變更，行為和 Backend Go CD 相同。
- Backend CI 的 `push` 與 `pull_request` 監聽同一組路徑。
- 建立 `delivery-pipelines` spec，把 `infrastructure-environments` 的兩個發版 requirement 搬過去。
- 看守測試與文件改成新規則。

**Non-Goals:**

- 不改共用部署 workflow `deploy-backend-component.yml`：它已經支援 `skip` 與 `skip_notice_paths`。`fail` 仍是合法的輸入，留給日後需要的呼叫端。
- 不改「要部署（tag 不存在）時，版號必須是 `main` 目前宣告的版號，否則失敗」的關卡，也不改 concurrency。
- 不改 Web 的管線：Web 部署改成先過 CI 與版號關卡、抽出共用的發版流程，都屬於 CI/CD 第二批。
- 不做平台發版線（下一個 change），也不做不受 paths 過濾影響的必要檢查（另開 change，先以 `/spectra-discuss` 比較做法）。
- 不把 Go 的發版需求（`backend-ai-photo-parser` 的「Go releases deploy production through their own workflow」）搬到 `delivery-pipelines`，這次只搬計畫指定的兩個。
- 不在略過時檢查「`main` 目前宣告的版號是否已經有 tag」：這個 warning 要改共用部署 workflow，留給下一個會修改它的 change「平台發版線」實作（見 Risks 的排隊取代）。

## Decisions

### Backend CD 版號已發布時略過並列出未部署的變更

**Supersedes**: 01-manage-all-environments-with-cloudformation / Backend CD 改用 CloudFormation 部署

這只取代原決策中「`backend-v<version>` tag 已存在時 job 失敗」這一點，CloudFormation 部署、映像以 digest 固定、版號必須等於 `main` 宣告的版號等其餘內容不變。

Backend CD 改傳 `on_tag_exists: skip`。版號已發布時 workflow 成功結束：不建置、不推送映像、不更新 stack、不建 tag 或 Release，並輸出 notice。

- 理由：失敗的結果在 main 上顯示紅色，卻沒有任何東西需要修，只是提醒「沒有 bump」。略過加上逐一列出的 notice，一樣能看出哪些變更還沒部署，也不會在只改 CI、文件或一致性檢查時逼人 bump 版號、重新部署正式環境。Backend Go CD 從上線（02-launch-ai-parser-in-production 的「Go 的獨立版號與 Backend Go CD」）就是這個做法。
- 替代方案：維持失敗，靠縮小 `push` 路徑避開。不採用：main 上跑的檢查會少於 PR 上的檢查，`backend-ci.yml` 本身仍逃不掉，第 3 個 change 新增的平台發版線也得各自設計一套路徑例外。

### 略過說明列出 Backend CD 會部署的五個路徑

Backend CD 傳入的 `skip_notice_paths` 依序是 `apps/backend`、`infra/photo-resources.yaml`、`infra/api-gateway.yaml`、`infra/params/prod-photo-resources.json`、`infra/params/prod-api-gateway.json`。

- 理由：notice 的意思是「這個路徑有變更，要 bump 版號後才會部署」，所以只列 Backend CD 實際會部署的內容。每個路徑也都在 `release_notes_paths` 內，部署之後變更會進入 Release Notes。這和 Backend Go CD 的看守規則相同：略過說明的每個路徑都要在 Release Notes 的路徑內。
- 替代方案：和 `release_notes_paths` 完全相同的七個路徑，多出兩個測試環境參數檔。不採用：測試環境參數檔由 Deploy Test 或本機部署套用，bump 後端版號也不會部署它們，列進「要 bump 才會部署」的清單會誤導。

### Backend CI 的 push 與 pull_request 監聽同一組路徑

**Supersedes**: 01-manage-all-environments-with-cloudformation / 一致性檢查的位置與 CI 分工

這只取代原決策中「`push` 只保留會影響正式部署的路徑」這一點，模板檢查 job、一致性檢查的位置與 Infra CI 的分工不變。

`push` 的 paths 改成和 `pull_request` 完全相同的清單：後端程式、兩份共用模板、四個參數檔（正式與測試）、`infra/contract/shared/**`、`infra/contract` 的根套件（`*.go`、`go.mod`、`go.sum`）與 `backend-ci.yml`。檔頭說明改成「兩個事件監聽同一組路徑；合併後 Backend CD 會依版號決定部署或略過」。

- 理由：原本的差異只為了避開必定失敗的 Backend CD；改成略過之後，這個理由就不存在了。路徑相同時，main 上的 Backend CI 一定跑過 PR 上跑過的檢查。這也和 Backend Go CI 現在的做法一致，符合對齊計畫「`<元件> CI`（PR 和 push 監聽同一組路徑）」的目標形狀。
- 代價：只改測試參數檔或一致性檢查的合併，也會在 main 上多跑一次 Backend CI，並觸發一次很快就結束的略過 run。

### 發版需求移到 delivery-pipelines

新增 capability `delivery-pipelines`，負責 CI 檢查、版號關卡、部署與發版流程。兩個 requirement 原樣搬過去：「Release workflows run only for commits pushed to main」與「Backend CD deploys production through CloudFormation」。後者在搬的同時改成略過，並補上兩個情境：「Backend CI 的 push 與 PR 監聽同一組路徑」與「只改一致性檢查的合併」。`infrastructure-environments` 以 REMOVED 標註兩者並寫明 Migration，之後只負責環境、stack、角色與資源接管。

- 理由：依對齊計畫的定案（「CI/CD 的 spec」），這個 change 本來就要修改這兩個 requirement，一起搬可以少改一次。
- 替代方案：留在 `infrastructure-environments`，只改 MODIFIED。不採用：第二批與平台發版線還會新增更多管線規則，不適合繼續放在描述環境的 spec。

### 只調整 workflow 與文件，不升版

依 lkai-codex-fallback 的決策「只調整 workflow，不升版」：這次只改 workflow、看守測試與文件，三個元件都不 bump 版號。

`apps/backend/CLAUDE.md` 會一起改，因為它寫著「沒 bump 時 Backend CD 在版號檢查失敗」，不改會和新規則矛盾。lkai-codex-fallback 的 Non-Goals 寫了「不修改 `apps/` 底下的文件」，那是它自己的範圍限制，理由是當時 Backend CD 會失敗，這次不受它約束。

這個檔案在 `apps/backend/**` 底下，合併後會觸發 Backend CI。Backend CD 由 `workflow_run` 觸發，執行的是預設分支上的 workflow 檔，合併後就已經是新規則，所以會略過，不會失敗。這同時是這個 change 在正式環境的驗收。

## Implementation Contract

**行為（合併後）**

- main 上的 Backend CD 遇到版號已發布時：
  - workflow 結論是 success。
  - build job 的 log 有一行 `::notice::backend-v<version> 已經發布，版號沒有 bump，這次略過建置、部署與發版；以下逐一列出自 backend-v<version> 以來各路徑有沒有變更`。
  - 上面的 notice 之後，五個路徑各一行 notice。沒有變更的寫「自 <tag> 以來，<路徑> 沒有變更」，有變更的寫「自 <tag> 以來，<路徑> 有 N 個 commit 的變更，這些變更要 bump 版號後才會部署」。
  - deploy job 與 release job 顯示 skipped。
  - 沒有推送映像、沒有 CloudFormation 變更集、沒有新的 tag 或 Release。
- 版號沒有 tag 時，Backend CD 的行為完全不變：
  - 建置。
  - 比對 `main` 的版號，不相同就失敗。
  - 依序部署兩個 stack。
  - 建立 tag 與 Release。
- Backend CI 在 `push` 到 main 與 `pull_request` 時，被同一組路徑觸發。

**介面**

- `.github/workflows/backend-cd.yml` 呼叫共用 workflow 的輸入：
  - `on_tag_exists: skip`。
  - 新增 `skip_notice_paths`，內容是決策「略過說明列出 Backend CD 會部署的五個路徑」列出的五行，順序相同。
  - 其餘輸入不變，`release_notes_paths` 仍是七個路徑。
  - 註解改成說明略過的意義，以及為什麼不列測試環境參數檔。
- `.github/workflows/backend-ci.yml`：
  - `on.push.paths` 與 `on.pull_request.paths` 是相同的字串清單，排序相同，路徑旁的註解可以不同。
  - `workflow_dispatch` 不變。
  - 檔頭說明改寫，不再說「push 與 pull_request 刻意不同」。
- 看守測試（`infra/contract/workflows`）：
  - `backend_cd_test.go`：
    - `backendCallerInputs` 的預期值改成 `on_tag_exists: skip`，並包含 `skip_notice_paths`。
    - 原本「Backend CD 傳入的 on_tag_exists 必須是 fail」的檢查改成必須是 `skip`。
    - 新增檢查：`skip_notice_paths` 剛好是那五個路徑，而且每個都在 `release_notes_paths` 內。
    - 描述 Python 是 `fail` 的註解一併更新。
    - 共用 workflow 對 `fail` 的處理（tag 已存在而且不是 skip 時 exit 1）是共用 workflow 的契約，仍保留檢查。
  - `backend_ci_test.go`：
    - `TestBackendCITriggerPaths` 改成檢查 `push` 與 `pull_request` 的路徑完全相同。
    - 兩者都涵蓋後端檔案樣本、測試環境參數檔、`infra/contract/shared` 與根套件的每個 `*.go` 檔。
    - 兩者都不涵蓋 `backendCIExcludedPaths`（例如 `infra/ai-parser.yaml`）。
    - 原本「push 不能含 pull_request 專屬樣式」的檢查移除，清單整併成一份。
- 文件：
  - 根目錄 `CLAUDE.md` 版號表的 backend 列改成 `Skip（notice）`。
  - 根目錄 `README.md` 的版號表與 Backend CD 說明改成略過；版號表補上原本缺少的 backend-go 列，CI/CD 表的 Backend CI 觸發條件補上 `infra/contract` 的一致性檢查。
  - `infra/README.md` 改寫以下段落：
    - Backend CI 觸發路徑的說明。
    - Backend CD 的 build job 說明。
    - 版號規則的條列。
    - Backend CD 與 Backend Go CD 的對照表。
    - 合併前檢查清單中「Backend CD 會因版號失敗」的敘述。
    - workflow 一覽表的 Backend CI 觸發條件與 Backend CD 說明、一致性檢查表的根套件列，以及標準回復段落中「重跑舊 run 時 Backend CD 會失敗」的敘述。
  - `apps/backend/CLAUDE.md` 的版號說明改成「沒 bump 時 Backend CD 略過，變更不會部署」。
  - 文件中「要部署時版號必須等於 `main` 宣告的版號」等仍然成立的敘述保留。
    - 重跑舊 run 現在會改成略過。凡是提到這件事的段落，都要改成「不會部署舊版本，所以仍不能當成回復方式」。

**失敗模式**

- 版號已發布而略過是成功的結果，不是警告或失敗。提醒只靠 notice。
- 版號沒有 tag、但不等於 `main` 宣告的版號時，build 與 deploy 照舊失敗。

**驗收**

- 本機：
  - `cd infra/contract && go test -count=1 ./...`、`gofmt -l .`、`go vet ./...` 通過。
  - 修改 workflow 前，新的看守測試會失敗；修改後通過。
  - `actionlint` 沒有新錯誤（main 上既有的 `deploy-pages.yml` SC2336 除外）。
- PR 上：Backend CI 被觸發並通過（這次改到 `backend-ci.yml` 與 `apps/backend/CLAUDE.md`）。Backend Go CI 與 Infra CI 通過。
- 合併後的 main：
  - Backend CI 成功。
  - Backend CD 結論是 success。
  - log 有「`backend-v2.0.2` 已經發布」與五行逐一路徑的 notice。
  - 沒有新的 `backend-v` tag，`prod-photo-resources` 與 `prod-api-gateway` 沒有新的 stack 事件。

**範圍**

- 範圍內：`backend-cd.yml`、`backend-ci.yml`、`infra/contract/workflows` 的兩個看守測試（`backend_cd_test.go`、`backend_ci_test.go`）、上述四份文件、兩份 delta spec。
- 範圍內（連帶修改）：只因搬移 requirement 而更新 `spectra-scenario` 標註或測試名稱引用的 `infra/contract/shared/photo_resources_test.go`、`infra/contract/workflows/backend_go_cd_test.go`、`infra/contract/workflows/infra_ci_test.go`；以及 verify 指出的既有缺口：在 `infra/contract/workflows/web_cd_test.go` 補上 Web CD「Release from a push to main」的看守測試（只補測試，不改 Web 管線）。
- 範圍外：見 Non-Goals。

## Risks / Trade-offs

- [忘記 bump 版號時，變更不會部署，而且 main 上是綠色] → notice 逐一列出哪個路徑有變更、要 bump 才會部署。`infra/README.md` 的合併前檢查清單保留「有改後端程式、模板或正式參數檔就要 bump」。Backend Go CD 一直是這個做法。
- [Backend CI 在 main 上多跑幾次] → 多出的觸發只來自測試環境參數檔與一致性檢查的變更。Backend CD 的略過 run 不建置映像，所以多出來的時間只有 checkout 與版號檢查。實際長度沒有量過，可以在合併後的那次 run 確認。
- [略過的綠色 run 可能取代等待中的部署 run] → `backend-cd` group 只保留一個執行中與一個等待中的 run，較新的等待 run 會取代較舊的；排隊順序取決於 Backend CI 跑完的先後。例如 bump 到新版號的 commit 的 run 正在等待時，一個較早、版號已經發布過的 commit 的 run 進來取代它，輪到時因 tag 已存在而略過，結果是綠色，新版號沒有部署，只剩被取消的那個 run 留下痕跡。舊規則下這類 run 會失敗而顯示紅色；push 路徑放寬之後，這種組合也比較容易出現。（PR #57 的 AI Review 指出。）
  - 發現方式寫進 `infra/README.md`：合併 bump 版號的 PR 之後，確認 `main` 宣告的版號有對應的 `backend-v` tag 與 Release；沒有就找被取消的 Backend CD run 重跑。
  - 後續改進：略過時比對 `origin/main` 宣告的版號，那個版號還沒有 tag 就輸出 `::warning::`。這要改共用部署 workflow，由「平台發版線」實作（見 Non-Goals），屆時三條使用略過的發版線都適用。
