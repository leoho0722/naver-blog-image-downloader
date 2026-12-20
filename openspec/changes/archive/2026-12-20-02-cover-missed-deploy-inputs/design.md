## Context

部署內容的比對（`block-stale-same-version-release` / 部署內容由 stacks 與新輸入 image_source_paths 組成）把「每個 stack 的模板與正式參數檔，加上呼叫端以 `image_source_paths` 列出的映像來源」當成一條發版線的部署內容，在 build、deploy 與建立 tag 之前比對它和 `main`（版號還沒有 tag 時），或和 tag 所在的 commit（略過時）。比對以 `git diff --quiet <A> <B> -- <路徑…>` 進行。

issue #134 指出兩個會改變部署結果、卻不在比對範圍內的輸入：

1. Python 線的映像來源沒有列 `apps/backend/Dockerfile.dockerignore`。Docker 文件（Build context 的 `.dockerignore files` 一節）說明：Dockerfile 旁的 `<Dockerfile 名稱>.dockerignore` 與建置目錄根部的 `.dockerignore` 同時存在時，前者優先。repo 目前沒有這個檔案；合約測試 `requireImageSourcePaths` 要求沒有萬用字元的映像來源必須存在，所以它列不進去。Go 線的映像來源是整個 `apps/backend-go`（排除測試檔、`testdata` 與 `.md`），已涵蓋這個檔案。
2. 呼叫端 workflow 的 `stacks` 改指到另一個早已存在、內容不同的參數檔時，比對只看「選定的路徑」，看不出「這個 stack 改用另一個檔案」。同一類缺口還有：模板改指到另一個既有模板，以及有映像的線把 `dockerfile_path` 改指到建置目錄裡另一個既有的 Dockerfile。

本次查證的現況：

- `Validate inputs`（`.github/workflows/deploy-component.yml` 的 build job）以 `STACK_PATTERN` 檢查每一行 `stacks` 的格式並確認模板與參數檔存在；映像來源只檢查格式，不檢查是否存在；`dockerfile_path` 只要求格式合法而且是檔案。
- 四個正式 stack 都已符合「檔名由 stack 名稱決定」：`prod-photo-resources` → `infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`；`prod-ai-parser` → `infra/ai-parser.yaml`、`infra/params/prod-ai-parser.json`；`prod-photo-storage` → `infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`；`prod-api-gateway` → `infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json`。`infra/` 與 `infra/platform/` 沒有同名模板。
- 兩條有映像的線：Python 是 `apps/backend/Dockerfile` 與建置目錄 `apps/backend`，Go 是 `apps/backend-go/Dockerfile` 與 `apps/backend-go`，都已是「建置目錄底下的 `Dockerfile`」。
- 在本機以臨時 repo 驗證：`git diff --quiet A B -- <不存在的路徑>` 結束碼是 0；在 B 新增那個檔案後結束碼是 1。所以把一個目前不存在的路徑列進部署內容，平常不影響比對，新增它就會被當成差異。
- Infra CI 只在 `infra/**`、`.github/workflows/**`、`.github/actions/setup-cfn-lint/**` 變更時執行；Backend CI 只執行 `infra/contract` 的 `.`、`./shared`、`./platform` 三個套件，不含 `./workflows`。只改 `apps/backend` 的 PR 不會執行 `infra/contract/workflows` 的測試。
- 一次 run 使用的 `stacks` 等呼叫端設定，來自觸發當下 `main` 的呼叫端 workflow（`workflow_run` 的 workflow 檔取自預設分支），不是被部署的那個 commit。

這個 change 依賴 `01-share-main-snapshot-in-deploy-gates`：本 change 新增的內容比對行為測試使用 01 改過的內容步驟介面（內容步驟從版號步驟取得 `main` 的 SHA），所以要在 01 合併之後實作。

## Goals / Non-Goals

**Goals:**

- 同一個版號只新增 `apps/backend/Dockerfile.dockerignore` 時，三道比對都把它當成部署內容的差異，略過時的 warning 也列出它。
- 呼叫端無法讓某個 stack 改用另一個既有的參數檔或模板，也無法讓有映像的線改用另一個既有的 Dockerfile；這些嘗試在建置之前失敗，錯誤寫出規則要求的路徑。
- 合約測試與行為測試看守以上兩點，而且呼叫端目前的設定照常通過。

**Non-Goals:**

- 不把呼叫端 workflow 檔列進部署內容，也不另建「stack 對應參數檔」的清單檔（比較見 Decisions）。
- 不處理會改變部署目標、而不是改變同一個目標的內容的呼叫端設定：`aws_region`、`build_context`、`ecr_repository`、映像參數名稱，以及 stack 清單本身（新增、移除或改名 stack）。它們由各線的合約測試逐值固定（`TestBackendCDCallerPassesPythonInputs`、`TestBackendGoCDCallerPassesGoInputs`、`TestPlatformCDCallerPassesPlatformInputs` 逐值比對區域、建置目錄、repository 名稱與 stack 清單），改動一定會出現在合約測試的 diff 裡。
- 不改 Go 線與 Platform 線的映像來源。
- 不改建立 tag 之前比對的流程與只重跑 release 的判斷，那是 `03-refuse-release-only-reruns`（#133）。
- 不升版：只改 workflow、合約測試與文件，三個 AWS 元件的原始碼不變。

## Decisions

### Python 映像來源列入 Dockerfile.dockerignore

採用 issue 的第一種做法：Python 線的 `image_source_paths` 在 `apps/backend/.dockerignore` 之後加上 `apps/backend/Dockerfile.dockerignore`，合約測試 `requireImageSourcePaths` 的「沒有萬用字元的映像來源必須存在」加一個唯一的例外：路徑剛好是 `<dockerfile_path>.dockerignore` 時可以不存在。

例外只限這個檔名，是因為它的名稱由 Docker 依 Dockerfile 名稱決定，不是呼叫端可以隨意指定的路徑；其他映像來源仍必須存在，避免打錯字的路徑讓比對悄悄失效。

考慮過的做法：

- **以合約測試禁止這個檔案存在**（issue 的第二種做法）：測試放在 `infra/contract/workflows`，但只改 `apps/backend` 的 PR 不會執行它（Backend CI 不跑 `./workflows`，Infra CI 不看 `apps/**`），要先擴大兩個 CI 的觸發路徑或測試範圍才攔得到；而且日後真的需要這個檔案時，又要再改回來。不採用。
- **讓 `image_source_paths` 支援通用的「可不存在」標記**：需要定義新的語法並同時改 workflow 的驗證、Go 的解析與文件，只為了一個由 Docker 決定名稱的檔案，成本不值得。不採用。

### stack 名稱決定參數檔與模板

`Validate inputs` 在 `STACK_PATTERN` 通過之後，對每一行再檢查：

- 參數檔必須剛好是 `infra/params/<stack 名稱>.json`。
- 模板的檔名必須是 stack 名稱去掉 `prod-` 再加 `.yaml`，位置仍只能是 `infra/` 或 `infra/platform/`（沿用 `04-add-platform-release-line` / 模板路徑只允許 infra/ 根目錄或 infra/platform/）。
- 同名模板不能同時存在於 `infra/` 與 `infra/platform/`，否則失敗，不猜要用哪一個。

`STACK_PATTERN` 本身不變（bash 的正規表示式沒有可靠的反向參照，命名規則以字串比較寫在比對之後比較好讀），所以 `TestDeployComponentWorkflowStackTemplatePath` 的格式案例不受影響。

這是 issue 第二種做法「把部署對應抽成受追蹤的清單」的最小形式：對應關係由命名規則固定，不需要另一份清單檔。每個 stack 只剩一個合法的參數檔與模板，所以「改選另一個既有檔案」在建置之前就失敗；要改參數，只能改那個檔案的內容，而那個檔案就是部署內容。要讓 stack 改用別的檔案，只能改 stack 名稱，那等於部署另一個 CloudFormation stack，屬於上面 Non-Goals 說的部署目標變更。

考慮過的做法：

- **把呼叫端 workflow 檔列進部署內容**（issue 的第一種做法）：涵蓋所有呼叫端設定，但呼叫端檔案裡的註解、`release_notes_paths`、觸發條件等和部署結果無關的修改也會變成部署內容的差異：版號還沒有 tag 時，正在部署的 run 會因此失敗；版號已有 tag 時，略過的 run 會一直警告「要再 bump 才會部署」，和 `CLAUDE.md`「只改 workflow、沒動元件原始碼時不升版」的規則衝突。而且只改呼叫端檔案不會觸發 Backend CI，也就沒有會部署它的 CD run。另外一次 run 實際使用的是觸發當下 `main` 的呼叫端檔案，比對被部署 commit 的呼叫端檔案並不精確對應 run 的設定。不採用。
- **另建受追蹤的對應清單檔**（issue 的第二種做法的完整形式）：要新增清單檔、讓 workflow 在兩種 runner（Ubuntu 與 macOS 的 bash 3.2）解析它、把它列進部署內容，呼叫端仍要傳清單的路徑（這個路徑又成為可以改選的輸入）。現有四個 stack 都已符合命名規則，命名規則能達到相同效果而不需要新檔案。不採用。

### Dockerfile 固定是建置目錄底下的 Dockerfile

有映像時，`Validate inputs` 要求 `dockerfile_path` 剛好是 `<build_context>/Dockerfile`，不符就在建置之前失敗。這和「stack 名稱決定參數檔與模板」是同一類缺口：呼叫端改指到建置目錄裡另一個既有的 Dockerfile，映像內容改變，部署內容卻沒有差異（Python 線只列了 `apps/backend/Dockerfile`；Go 線雖然涵蓋整個目錄，但改選一個早已存在、沒有變動的 Dockerfile 一樣看不出差異）。

固定 Dockerfile 的名稱也讓 Docker 專用的 ignore 檔名固定為 `<build_context>/Dockerfile.dockerignore`，和上一個決策的例外一致。

考慮過的做法：只把 Dockerfile 改選留給合約測試逐值固定（現在 `dockerfile_path` 已逐值比對）。合約測試只在 PR 審查時提醒，不能讓部署關卡發現；而規則本身只有一行比較，成本很低。不採用。

### 命名規則同時由合約測試看守

Go 端解析 `stacks` 的共用函式 `parseStackLinesWithImage`（`infra/contract/workflows/helpers_test.go`）把違反命名規則的行列進回傳的 problems（那一行仍列進解析出的 stack，比照「重複的 stack」的處理）。2026-12-20 讀過原始碼，會回報這些 problems、因此在 PR 階段就發現違反規則的 `stacks` 的是：

- 三條 AWS 線的呼叫端設定測試：`TestBackendCDCallerPassesPythonInputs`、`TestBackendGoCDCallerPassesGoInputs`、`TestPlatformCDCallerPassesPlatformInputs`（另有 `TestBackendCDUpdatesProductionStacksInOrder`、`TestPlatformCDUpdatesPhotoStorageBeforeAPIGateway` 也回報）。
- `deploy_test_test.go` 的 `deployTestRequireProductionStacks`：`TestDeployTestIsNotTriggeredByMerges` 對每個傳入 `stacks` 的 workflow 呼叫它。現在的值都是 `prod-` 開頭而且符合命名規則，不受影響。
- `image_inputs_behavior_test.go` 的 `callerValidateFiles`：問題一出現就讓測試失敗。

發版線表（`release_lines_test.go`）以 `line.Stacks, _ =` 只取解析出的清單、丟掉 problems，註解寫明格式問題由各條線自己的測試檢查；它不是這個規則的看守，維持不變。`requireImageSourcePaths` 依呼叫端的 `dockerfile_path` 算出可以不存在的那一個路徑。

### 行為測試實際執行驗證步驟與比對步驟

- `image_inputs_behavior_test.go`：實際執行 `Validate inputs`，在暫存目錄放入規則外的既有檔案（例如另一個 `infra/params/prod-*.json`、另一個名稱的模板、兩個目錄的同名模板、`apps/example/Dockerfile.alt`），確認每種改選都失敗，錯誤是一行 `::error::` 並寫出規則要求的路徑。
- `content_check_behavior_test.go`：以臨時 repo 實際執行內容比對步驟與略過時的 warning 步驟，確認同一個版號只新增 `apps/backend/Dockerfile.dockerignore` 時，build 與 deploy 的比對都失敗並列出它，tag 已存在時的 warning 也列出它。

## Implementation Contract

**行為**

- Backend CD 的部署內容依序是：`infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`、`apps/backend/Dockerfile`、`apps/backend/.dockerignore`、`apps/backend/Dockerfile.dockerignore`、`apps/backend/pyproject.toml`、`apps/backend/uv.lock`、`apps/backend/src`。`Dockerfile.dockerignore` 不存在時，所有比對結果和現在相同。
- `Validate inputs` 對每一行 `stacks`：參數檔不是 `infra/params/<stack 名稱>.json`、模板檔名不是 `<stack 名稱去掉 prod->.yaml`，或 `infra/` 與 `infra/platform/` 都有這個檔名的模板時，步驟失敗，訊息是一行 `::error::`，寫出 stack 名稱、呼叫端傳入的路徑與規則要求的路徑。有映像時 `dockerfile_path` 不是 `<build_context>/Dockerfile` 也一樣失敗。失敗都發生在建置映像、取得 AWS 憑證之前。
- 三個呼叫端（`backend-cd.yml`、`backend-go-cd.yml`、`platform-cd.yml`）現有的設定照常通過，`deploy_content_paths` 只有 Backend CD 多了一行。

**介面**

- `deploy-component.yml` 的輸入名稱與格式不變；`stacks` 與 `dockerfile_path` 的說明註解寫明命名規則。
- `backendImageSourcePaths`（`backend_cd_test.go`）是六項，`requireImageSourcePaths` 的存在檢查只略過 `<dockerfile_path>.dockerignore`。
- `parseStackLinesWithImage` 的簽章不變，違反命名規則時在 problems 加一筆說明。

**驗收**

- `TestBackendCDCallerPassesImageSourcePaths`、`TestDeployComponentValidateInputsPassesReleaseLineSettings` 通過，後者的 Backend 預期部署內容多了 `apps/backend/Dockerfile.dockerignore`。
- 新增的 `Validate inputs` 行為測試（函式名稱以 `TestDeployComponentValidateInputs` 開頭）涵蓋：改選既有參數檔、改選名稱不同的既有模板、兩個目錄的同名模板、改選既有的另一個 Dockerfile，每一種都失敗；`parseStackLinesWithImage` 的單元測試涵蓋同樣的 stack 案例；`deploy_component_test.go` 新增以 `TestStackTemplate` 開頭的 repo 層級測試，確認 `infra/` 與 `infra/platform/` 沒有同名的 `.yaml` 模板。
- 新增的內容比對行為測試涵蓋：同版號只新增 `apps/backend/Dockerfile.dockerignore` 時 build 與 deploy 的比對都失敗並列出它；tag 已存在時略過的 warning 列出它。
- 每個新測試以 `// spectra-scenario: delivery-pipelines / <Scenario> [/ <Example>]` 標註，`spectra coverage 02-cover-missed-deploy-inputs` 列出的情境都有測試。
- 容器內 `(cd infra/contract && gofmt -l . && go vet ./... && go test -race -count=1 ./...)` 通過，`gofmt` 沒有輸出。

**範圍**

- 在範圍內：`deploy-component.yml` 的 `Validate inputs` 與輸入說明、`backend-cd.yml` 的 `image_source_paths`、上述合約與行為測試、`infra/README.md` 的「Backend CD」中部署內容與 `stacks` 規則的說明。
- 不在範圍內：部署內容比對步驟本身、略過時的報告步驟、`release-component.yml`、Web CD、CI 的觸發路徑。

## Risks / Trade-offs

- [日後新增 stack 時檔名受限] → 新 stack 的模板與參數檔必須依 stack 名稱命名；錯誤訊息寫出規則要求的路徑，`infra/README.md` 也寫明規則。
- [改 stack 名稱、區域、建置目錄等部署目標仍不在部署內容裡] → 這些變更由各線的合約測試逐值固定，改動一定會出現在 PR 的合約測試 diff；它們改變的是部署目標，不是同一個目標的內容，不屬於 #134 的範圍。
- [與 `03-refuse-release-only-reruns` 修改同一個需求] → 兩個 change 都以 MODIFIED 改寫「Release workflows deploy only the latest content of a version」。後合併（或後封存）的一方要以當時 `main` 的需求全文為基準重新套用自己的修改，避免蓋掉對方的內容。
- [依賴 01 的內容步驟介面] → 實作前先確認 `01-share-main-snapshot-in-deploy-gates` 已合併；內容比對的行為測試沿用 01 改過的測試輔助函式。
- [Go 線的映像來源已涵蓋 `Dockerfile.dockerignore`，兩條線寫法不同] → Go 線以整個目錄加排除行表達，本來就包含它；Python 線是逐項列出，所以需要明確加一行。合約測試分別看守兩條線的清單。
