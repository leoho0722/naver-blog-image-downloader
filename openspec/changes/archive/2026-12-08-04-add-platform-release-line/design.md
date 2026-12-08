## Context

- **現況**：
  - API Gateway 模板在 `infra/api-gateway.yaml`，由 Backend CD 在更新 `prod-photo-resources` 之後一起部署（共用部署 workflow 的 `stacks` 輸入有兩行）。
  - Backend CI 監聽並檢查兩份共用模板；一致性檢查 `infra/contract/shared` 同時涵蓋 photo-resources 與 API Gateway。
  - Backend Go CI 也監聽 API Gateway 模板，因為 `apps/backend-go/infra_contract_test.go` 與 `infra/contract/aiparser` 會讀它的 AI 路由與呼叫權限。
  - Deploy Test 以同一份模板部署 `test-api-gateway`；Infra CI 以 `cfn-lint infra/*.yaml` 檢查所有模板，刻意不接任何 CD。
- **共用部署 workflow**（`deploy-backend-component.yml`）：映像是必填，`stacks` 至少要有一個接收映像的 stack，模板路徑只接受 `infra/<檔名>.yaml`。版號已發布而略過時，不比對 `main` 的版號（`03-unify-version-rule` 刻意的順序）。
- **已確認的事實（2026-12-05）**：
  - 自 `backend-v2.0.2` 以來，`infra/api-gateway.yaml` 與 `infra/params/prod-api-gateway.json` 沒有任何 commit（`03-unify-version-rule` 合併後 Backend CD 的略過說明也這樣顯示），所以正式的 `prod-api-gateway` 與 repo 的模板一致。
  - 正式部署角色 `naver-deploy-prod` 的 CloudFormation 權限範圍是 `stack/prod-*/*`，信任條件是 `production` environment，不限定 workflow 名稱（`infra/account-bootstrap.yaml`）。
  - 還沒有任何 `platform-v` tag；API Gateway 模板在歷史上有 3 個 commit，它的兩個參數檔有 2 個（#40、#43）。
- **計畫依據**：「後端與 CI/CD 對齊計畫」artifact（2026-12-04 定案）的「平台發版線」決策，以及 `03-unify-version-rule` 的 Non-Goals「不在略過時檢查 `main` 目前宣告的版號是否已經有 tag：這個 warning 要改共用部署 workflow，留給下一個會修改它的 change『平台發版線』實作」。

## Goals / Non-Goals

**Goals:**

- API Gateway 改由獨立的平台發版線部署：版號檔 `infra/platform/VERSION`、tag `platform-v<版號>`、自己的 CI 與 CD；Backend CD 不再部署它。
- 共用部署 workflow 支援不建置映像的發版線，兩個後端的行為不變。
- 略過的 run 發現 `main` 宣告的版號還沒有 tag 時，輸出 warning。
- 合併後第一次由 Platform CD 部署 `prod-api-gateway`，CloudFormation 回報沒有變更，並建立 `platform-v1.0.0`。

**Non-Goals:**

- 不搬照片 bucket（下一個階段「照片 bucket 拆出」）。
- 不抽出三條線共用的發版流程（CI/CD 對齊第二批）。共用部署 workflow 改名原本也在這裡，已由決策「共用部署 workflow 改名為 deploy-component.yml」提前處理。
- 不統一 cfn-lint 的版號來源（`01-align-backend-ci` 的 Non-Goals 已排給第二批）。
- 不改 API Gateway 的資源、路由、CORS 或節流；不改帳戶基礎 stack 與 AWS 上的角色。
- 不抽出三個模板子套件共用的測試輔助套件（見決策「API Gateway 的一致性檢查拆成 platform 子套件」）。
- 不重畫 `.archify/` 的架構圖：`.archify/workflow-naver-github-workflows-20261204-075349` 是 2026-12-04 的快照，照片 bucket 拆出與 CI/CD 對齊第二批都還會改 workflow 的結構，等第二批完成後一次重畫；在那之前以 `infra/README.md` 的 workflow 一覽為準。

## Decisions

### 平台發版線的檔案位置與首版版號

新增 `infra/platform/`：版號檔 `infra/platform/VERSION`（純文字，第一行是 `1.0.0`），API Gateway 模板以 `git mv` 搬到 `infra/platform/api-gateway.yaml`；之後的 `photo-storage.yaml` 也放這裡。參數檔照舊留在 `infra/params/`（`prod-api-gateway.json`、`test-api-gateway.json`），stack 名稱不變。tag 前綴 `platform-v`，和 `backend-v`、`backend-go-v`、`web-v` 互不為開頭，找「上一個 tag」時不會混到其他元件。

- 理由：照計畫的定案。版號檔用純文字，沿用共用 workflow 已支援的 `plain-text` 讀法（和 Go 的 `VERSION` 相同），不需要新的讀取方式。
- 替代方案：模板留在原位，只新增 `infra/platform/VERSION`。不採用：「哪些模板歸平台發版線」要靠清單記住，路徑本身看不出來；放進同一個目錄後，Platform CI 的觸發路徑與略過說明都能直接用 `infra/platform`。

### 共用部署 workflow 改成映像可選

`dockerfile_path`、`build_context`、`ecr_repository` 三個輸入改為選填（預設空字串）。驗證規則：三個都填或都不填，只填一部分就在建置前失敗。都填時規則不變（檔案要存在、至少一個 stack 接收映像）；都不填時，`stacks` 不能有接收映像參數的 stack。沒有映像時：build job 照樣驗證輸入、檢查版號與 tag、輸出略過說明，但不建置、不存檔、不上傳映像；deploy job 照樣確認 commit 在 main、確認版號仍是 main 宣告的版號、檢查帳號 ID、以 OIDC 取得憑證、依序更新 stack，但不下載、不載入映像、不登入 ECR、不推送。job 的 id 與名稱不變（`Build image`、`Deploy to production`、`Release Notes & GitHub Release`），兩個後端的 run 看起來和現在相同。

- 理由：計畫的定案「共用部署 workflow 改成映像可選」。版號關卡、main 檢查、concurrency 的責任分工與發版都已經在共用 workflow，平台只是少了映像。延續 `02-launch-ai-parser-in-production` 的「先抽出 CD 的共用部分」：選 reusable workflow 是因為部署步驟一律來自 main，不會執行被部署版本的程式。
- 替代方案一：為平台另寫一份不含映像的 workflow。不採用：版號關卡、main 檢查、略過說明與發版會有兩份，日後只改一份就會不一致。
- 替代方案二：job 名稱依有沒有映像動態改變。不採用：看守測試與文件都以固定名稱指認 job，動態名稱只換來 Platform CD 畫面上少一個「Build image」字樣；改在 build job 的 log 說明這條線沒有映像。

### 模板路徑只允許 infra/ 根目錄或 infra/platform/

`stacks` 每一行的模板欄位從 `infra/<檔名>.yaml` 放寬為 `infra/<檔名>.yaml` 或 `infra/platform/<檔名>.yaml`（白名單，只多 `platform/` 這一個目錄）。共用部署 workflow 的 `STACK_PATTERN` 與看守測試的 `stackLinePattern` 逐字相同，`BASH_REMATCH` 的分組編號維持不變。stack 名稱必須以 `prod-` 開頭、參數檔必須是 `infra/params/prod-*.json` 的規則不變。

- 理由：平台模板放在 `infra/platform/`。白名單擋得住 `..` 與 `infra/` 之外的路徑，也擋得住 `infra/params/`、`infra/contract/` 底下被誤當成模板的 YAML；之後新增發版線的模板目錄時，要明確改這個格式與它的看守測試。
- Supersedes：原決策「模板路徑允許 infra/ 底下一層子目錄」（任意一層小寫英數與連字號的子目錄，任務 1.1 照它實作）。PR #78 的 AI 審查指出它也接受 `infra/params/x.yaml`、`infra/contract/x.yaml`，使用者決定改成白名單，由任務 3.5 修改。

### 共用部署 workflow 改名為 deploy-component.yml

`.github/workflows/deploy-backend-component.yml` 以 `git mv` 改名為 `.github/workflows/deploy-component.yml`，`name` 從 `Deploy Backend Component` 改成 `Deploy Component`，映像 artifact 的名稱與檔名從 `backend-image`（`backend-image.tar.gz`）改成 `component-image`（`component-image.tar.gz`）。三個呼叫端的 `uses:`、其他 workflow 的註解、`infra/contract/workflows` 保存檔名的常數與 `TestBackendDeployWorkflow` 開頭的測試函式（改成 `TestDeployComponentWorkflow` 開頭）、現行文件一併更新；其他輔助函式名稱不改。

- 理由：這個 workflow 現在也部署沒有映像的平台發版線，名稱寫著 backend 會讓人以為只用於後端。
- 不影響部署權限：正式與測試部署角色的 OIDC 信任條件是 `token.actions.githubusercontent.com:sub` 等於 `<前綴>:environment:production`／`environment:test`（`infra/account-bootstrap.yaml`），不看 workflow 檔名。進行中的 run 使用自己 commit 的檔案，不受影響。
- 不改的地方：`.archify/` 的圖不重畫（沿用 Non-Goal），`openspec/changes/archive` 與主 spec 裡 archive 自動產生的 `@trace` 紀錄不改（它們記錄當時的檔名）。共用部署 workflow 的測試仍放在 `backend_cd_test.go`，搬出留給第二批（見後續事項）。
- Supersedes：proposal Non-Goals 原本把改名排在 CI/CD 對齊第二批；PR #78 的 AI 審查提出後，使用者決定提前在這個 change 處理，由任務 3.6 修改。「抽出三條線共用的發版流程」仍屬第二批。

### 略過時 main 的版號還沒有 tag 就輸出 warning

build job 在 Report skipped release 之後新增一個獨立的步驟 `Warn if main's version is unreleased`，條件和 Report skipped release 相同（`steps.version.outputs.skip == 'true'`）。它讀取 `origin/main` 同一個版號檔宣告的版號（build job 前面的步驟已取得 `origin/main` 與所有 tag），那個版號沒有同一前綴的 tag 時輸出一行 `::warning::`；讀不到合法的三段版號時，輸出另一行 warning 說明無法確認。這個步驟一定以 0 結束：會失敗的指令都寫在 `if` 的條件裡，沒有 `exit`，也不設 `continue-on-error`（build job 的看守測試禁止任何步驟設它）。版號步驟 Extract version and check release tag 的關卡邏輯（略過時不比對 main、出錯就失敗）與對應的看守測試不動，只有讀版號的方式依下一個決策改成 sed。三條使用略過的發版線（Backend CD、Backend Go CD、Platform CD）都適用。

- 理由：`03-unify-version-rule` 的 Risks「略過的綠色 run 可能取代等待中的部署 run」：被取代的部署 run 只留下 cancelled，這個 warning 讓取代它的那個 run 留下黃色提醒。
- 不放進版號步驟：版號步驟是「不把舊 commit 部署到正式環境」的關卡，現有的三個看守測試把它固定成「略過時不讀 main」「剛好呼叫兩次 `read_version`」「沒有 `true`、`:` 之類的放行寫法」。把一定不能失敗的提醒放進同一段腳本，兩種相反的失敗政策只能靠程式的位置區分，之後修改這個步驟的人要同時顧兩套規則。獨立成步驟後，關卡維持嚴格，提醒的「不影響結論」也由它自己的看守測試保證。
- 代價：`read_version` 在檔案裡多一份（build 的版號步驟、deploy 的比對步驟、這個步驟各一份）。三份的寫法依下一個決策統一，由看守測試確認逐字相同。
- 不讓它失敗：`03-unify-version-rule` 刻意讓略過不比對版號，避免沒有保護作用的紅色結果；warning 只提醒，不改變略過的結論。
- 已知誤報：沒有 bump 的 commit 與 bump 版號的 commit 先後合併時，前者的 CD 略過的那一刻，後者的 CI 可能還在執行，還沒有任何 CD run；較新版號的部署 run 在 group 裡等待時也一樣。所以 warning 先請讀的人排除這兩種情況，再去找被取消或失敗的 run。warning 只出現在綠色 run 的註記裡，`infra/README.md` 既有的「合併 bump 版號的 PR 之後，確認 `main` 宣告的版號有對應的 tag」保留，不因為有了 warning 而拿掉。

### 三份 read_version 統一用 sed 讀版號

共用部署 workflow 裡讀版號的 `read_version` 有三份：build 的版號步驟、deploy 的 Verify version is still declared on main，以及上一個決策新增的 warning 步驟。三份統一成 deploy 現在的寫法：pyproject 以 `sed -n '/^\[project\]/,/^\[/{s/^version *= *"\([^"]*\)".*/\1/p;}'` 只讀 `[project]` 區段裡雙引號的 `version`，純文字讀第一行（`sed -n 1p`）。build 的版號步驟不再以 `python3` 的 `tomllib` 解析，三份函式逐字相同，由看守測試確認。

- 理由：改之前 build 用 `tomllib`、deploy 用 sed（deploy job 持有 AWS 憑證，規則是不執行任何語言環境）。`tomllib` 能讀的寫法比 sed 多，例如單引號的 `version = '2.0.3'`：這種版號檔在 build 通過、建好映像，到 deploy 才失敗。deploy 本來就要求 sed 讀得懂，`tomllib` 多接受的寫法最後一樣會失敗，所以統一成 sed 不會擋掉原本能部署的情況，反而讓這種錯誤在建置映像之前就出現。`TestBackendCDDeploySedReadsPyprojectVersion` 已經以這個 sed 樣式檢查 `apps/backend/pyproject.toml`，`uv version --bump` 寫出的也是雙引號。
- 關卡的邏輯不變：build 的版號步驟照樣先檢查 tag、只在沒有略過時比對 main、出錯就失敗，只改讀版號的那一行；它的看守測試從「剛好一個 `python3` 而且用 `tomllib`」改成「沒有 `python3`、sed 樣式和 deploy 的相同」。
- 不抽成只有一份：GitHub Actions 的步驟之間不能共用 shell 函式。抽成腳本檔或本機 action 會從被部署的 commit 讀程式（版號關卡的邏輯應該來自 `main`，持有憑證的 deploy job 也不執行被部署版本的內容）；放進 workflow 層級的環境變數再 `eval`，actionlint、shellcheck 與看守測試都看不到函式內容。所以保留三份，以測試綁住。

### 兩個略過步驟以行為測試實際執行腳本

在 `infra/contract/workflows` 新增行為測試：從共用部署 workflow（改名後是 `deploy-component.yml`）的 build job 取出 `Warn if main's version is unreleased` 與 `Report skipped release` 兩個步驟的 `run` 腳本，在 `t.TempDir()` 建立臨時 git repo（一個當遠端；另一個比照 actions/checkout 以 SHA 取出的做法，只 fetch 遠端分支到 `origin/*` 與所有 tag、沒有本機分支、detached HEAD，被檢查的 commit 可以落後於 `origin/main`），步驟 `env` 的值由測試直接給定（`${{ }}` 運算式只有 GitHub 會展開），以 PATH 找到的 bash 加上 GitHub 對 `shell: bash` 使用的參數 `--noprofile --norc -eo pipefail` 執行，檢查結束碼、標準輸出與標準錯誤（GitHub 兩者都會解析 workflow 命令）。

- 理由：現有的看守測試讀的是腳本文字（會失敗的指令只在 `if` 條件裡、沒有 `exit`），能擋住結構被改壞，卻看不到分支實際輸出的值：warning 有沒有寫出 `main` 的版號與缺少的 tag，略過說明替每個路徑算出幾個 commit。這兩個步驟都由分支決定輸出，屬於要測試的範圍。warning 原本只在任務 1.2 以 scratchpad 的臨時 git repo 手動模擬一次，之後修改腳本的人沒有東西擋；改成永久的測試，由 Infra CI 每次執行。
- 斷言的對象：GitHub 會解析的 workflow 命令（`::warning::`、`::notice::`）、填進去的值（版號、tag、路徑、commit 數）、行數與順序、結束碼；不比對整句措辭，句子改寫不應讓測試失敗。
- 代價：這是 repo 裡第一個執行外部程式的測試，依賴 runner 上的 `bash` 與 `git`（GitHub 的 ubuntu runner 都有，測試不需要網路）；找不到時以 `t.Skip` 寫出原因，不靜默通過。執行時間會多幾秒（估計，以 `go test -v` 顯示的耗時確認）。
- 不做：build job 的其他步驟（版號步驟、映像步驟需要 `GITHUB_OUTPUT`、Docker 或 AWS）不執行，維持現有的結構檢查。

### Platform CI 獨立於 Infra CI

新增 `.github/workflows/platform-ci.yml`（名稱 `Platform CI`）：`push` 與 `pull_request` 監聽同一組路徑，兩個 job 都只讀取。`template-lint` 以鎖定版本的 cfn-lint 檢查 `infra/platform/*.yaml`；`contract-tests` 在 `infra/contract` 執行 `go test -race -count=1 . ./platform`（根套件與 `platform` 子套件，見決策「PR #78 第五次 AI 審查的修正」）。concurrency 的寫法比照 Backend Go CI：PR 以編號分組並取消舊 run，push 與手動執行以 run_id 各自成組，不會被取消。不加自動修正 job：`infra/contract` 的 gofmt 由 Infra CI 檢查，自動修正排在第二批。

- 理由：Infra CI 依 `01-manage-all-environments-with-cloudformation` 的設計刻意不接任何 CD；Platform CD 需要一個「通過才部署」的 CI，和 Backend CI 之於 Backend CD 相同。
- cfn-lint 的版號：照樣寫 `cfn-lint==1.61.0`，看守測試確認三個 CI（Backend CI、Infra CI、Platform CI）寫的是同一個版本；只留一處是第二批的事。

### Platform CD 接在 Platform CI 之後並自成 concurrency group

新增 `.github/workflows/platform-cd.yml`（名稱 `Platform CD`），寫法比照 Backend Go CD：以 `workflow_run` 接在 Platform CI 之後，四個來源條件（成功、push、本 repo、main）同時用在 concurrency group 與呼叫 job 的 `if`；合格的 run 進 `platform-cd`，不合格的進 `platform-cd-skipped-<run_id>`，`cancel-in-progress: false`。呼叫共用部署 workflow 時不傳三個映像輸入，`stacks` 只有 `prod-api-gateway`。

- 理由：三條發版線各自序列化、互不等待。函式 stack 與 API Gateway stack 可以同時更新：換映像不改變函式 ARN；export 名稱由兩邊各自的測試與新增的對照測試固定（見 Implementation Contract）。新增 export 時順序錯了，CloudFormation 會直接失敗（匯入不到 export），不會改到現有資源（計畫的「為什麼要有平台發版線」）。
- 部署順序不再自動保證：這次之前，Backend CD 在同一個 run 先更新 `prod-photo-resources` 再更新 `prod-api-gateway`，新增 Python 路由時 handler 一定先上線。拆線後，對既有函式新增路由、改整合屬性（payload 格式、逾時）或 CORS 標頭時，匯入的 ARN 沒有變，CloudFormation 不會失敗，路由可能比程式先上線；Platform CD 不建置映像，通常會比 Backend CD 先跑完（推論，沒有量測）。規則沿用 `infra/README.md`「兩條發版線的部署順序」既有的做法：需要程式配合的路由或整合變更，先合併並發布提供方（bump 後端版號），確認部署成功後，再以另一個 PR bump 平台版號。Go 的路由本來就照這個規則，這次只是 Python 也適用。不為此加自動化：README 已寫明出現一次失敗再考慮。

### Backend CD 只部署 photo-resources，略過說明改為三個路徑

**Supersedes**: 03-unify-version-rule / 略過說明列出 Backend CD 會部署的五個路徑

Backend CD 的 `stacks` 只剩 `prod-photo-resources`；`release_notes_paths` 改為 `apps/backend`、`infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`、`infra/params/test-photo-resources.json`；`skip_notice_paths` 改為 `apps/backend`、`infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`。Backend CI 的觸發路徑與模板檢查拿掉 API Gateway 的模板與兩個參數檔。

- 理由：`03-unify-version-rule` 的原則不變：略過說明只列 Backend CD 實際會部署的內容，每個路徑都在 Release Notes 的路徑內。API Gateway 改由平台部署之後，它的模板與參數檔不再屬於 Backend CD，留在清單裡會誤導成「要 bump Python 才會部署」。

### API Gateway 的一致性檢查拆成 platform 子套件

新增 `infra/contract/platform`，由 Platform CI 執行：API Gateway 的全部檢查從 `shared` 搬過來，包括 `shared` 裡「涵蓋兩份模板」的三個檢查中屬於 API Gateway 的那一半（沒有公開入口、沒有帳號識別值、沒有 AI 開關）。`shared` 只留 photo-resources 的檢查，照樣由 Backend CI 執行，套件名稱不變。`platform` 自己帶一份 `helpers_test.go`，只放搬過去的檢查用得到的輔助函式（原本含公開入口偵測與它的自我檢查；兩者後來依下面「共用的輔助函式放在根套件」那一點搬到根套件 `infra/contract`，自我檢查在 `infra/contract/public_entry_test.go`）。

- 理由：照計畫的定案「`infra/contract/shared` 拆成兩個子套件」，每條發版線的 CI 只執行自己部署內容的檢查，觸發路徑也才能分開。
- 共用的輔助函式放在根套件：`shared` 與 `platform` 共用的、不依賴 `*testing.T` 的部分（模板在各環境的取值與化簡、取值輔助、公開入口偵測、帳號識別值偵測），以及 `shared`、`aiparser`、`platform` 三份相同的刪除政策分類表與分類檢查，移到根套件 `infra/contract` 的非測試檔，以回傳值、error 或問題清單提供（根套件的非測試檔不 import `testing`，沿用根套件既有的慣例）。各子套件的 `helpers_test.go` 只留接 `testing.T` 的薄包裝與自己專用的輔助函式；偵測與分類邏輯的自我測試（公開入口偵測的已知樣本、`TestDeletionClassificationTable`）在根套件只留一份。根套件的變動會觸發 Backend CI、Backend Go CI、Platform CI 與 Infra CI（觸發路徑都含 `infra/contract/*.go` 或 `infra/contract/**`），所以共用程式改壞時，每條線的 CI 都會跑到。
- Supersedes：原決策「輔助函式各自一份」（`platform` 自帶一份和 `shared` 相同的輔助函式與完整分類表，三份分類表逐字相同，任務 2.2 照它實作）。PR #78 的 AI 審查指出化簡邏輯一邊修了、另一邊沒跟上時沒有測試會失敗，使用者決定在這個 change 去重複，由任務 2.4 修改。
- `shared` 不改名：它仍是「各環境共用的模板」的檢查，改名要動 Backend CI 的路徑、spec 情境「Merge a contract-only change without a version bump」與文件，換不到實際好處；照片 bucket 拆出時再評估。`platform` 裡由三個「涵蓋兩份模板」的檢查拆出的那一半以 `TestPlatform` 開頭命名，`shared` 裡原本 `TestShared` 開頭的名稱不變。
- Python 的 export 與平台的匯入：拆開之前，`PythonFunctionArn` 在 photo-resources 的輸出檢查與 API Gateway 的匯入檢查各寫一份字面值，因為兩者同在 `shared`、同一個 CI 才總是一起執行；拆開後只改其中一邊，三個 CI 都會通過，要到部署時才被 CloudFormation 拒絕。所以 `platform` 新增一個對照測試，同時讀 photo-resources 模板的輸出與 API Gateway 模板的匯入，比照 Go 已有的 `TestAIParserInterfaceMatchesOtherTemplates`。它在 Platform CI 與 Infra CI（在 `infra/contract` 執行 `go test -race -count=1 ./...`，`infra/` 底下任何變更都會觸發）執行，所以只改 photo-resources 的 export 時也會在 PR 上失敗；不必把 photo-resources 加進 Platform CI 的觸發路徑。

### Backend Go CI、Deploy Test 與 Infra CI 只更新路徑

- Backend Go CI：兩組觸發路徑的 `infra/api-gateway.yaml` 改成 `infra/platform/api-gateway.yaml`；`apps/backend-go/infra_contract_test.go` 與 `infra/contract/aiparser` 讀模板的路徑一起改。
- Deploy Test：`test-api-gateway` 的模板改成 `infra/platform/api-gateway.yaml`，其餘不變（`02-launch-ai-parser-in-production` 已決定 Deploy Test 的形狀不同，不併入共用 workflow）。
- Infra CI：cfn-lint 的範圍改成 `infra/*.yaml infra/platform/*.yaml`。不用 `infra/**/*.yaml`，因為 `infra/contract/testdata/` 有刻意寫壞的 YAML 樣本。

### 版號：只有平台從 1.0.0 起算

Python、Go、Web 都不升版：這次沒有改到會部署的程式。合併後的連帶結果：

- Backend CD：`backend-v2.0.2` 已存在而略過，`apps/backend` 會顯示有變更（只有文件），另外兩個路徑沒有變更。
- Backend Go CD：`backend-go-v1.0.1` 已存在而略過，`apps/backend-go` 會顯示有變更（只有測試檔與 README，不會部署）。
- Platform CD：`platform-v1.0.0` 不存在，第一次部署 `prod-api-gateway`，預期沒有變更，成功後建立 tag 與 Release。

### PR #78 第二次 AI 審查的修正

PR #78 第二次推送（commit `fccf081`）的 LKAIKit Review 結論是「有建議修正的問題」，列出 6 項；使用者決定修第 2 到第 6 項，第 1 項維持後續事項。這些修正讓既有的檢查更嚴格，不改變 spec 描述的部署行為。

- 範圍內：
  - 公開入口偵測：`Principal`、`RouteKey` 化簡後不是文字（例如寫成 `Fn::ImportValue`，實際值由另一個 stack 決定）時，回報「無法確認」的錯誤，不再當成沒有公開入口。原本的略過是從 `shared`、`platform` 原樣搬到根套件的既有寫法。
  - `platform` 的匯出名稱對照：先確認 photo-resources 與 ai-parser 的匯出名稱沒有交集（同一個帳號與區域的 export 名稱必須唯一），再檢查匯入。比對邏輯抽成不依賴模板的函式，以已知樣本測試。
  - 四個 CI（Backend CI、Backend Go CI、Platform CI、Infra CI）對 `infra/contract` 執行 `go test` 的看守：改成共用一個檢查，要求指令逐字等於 `go test -race <套件>`。原本只確認有 `-race` 並略過其他選項，`go test -race -run=^$ ./platform` 這種一個測試都不執行的指令也會通過；四處是同一種寫法，所以一起改在共用的檢查。（之後由決策「PR #78 第五次 AI 審查的修正」改為逐字等於 `go test -race -count=1 <套件…>`，並涵蓋整個 job 的所有步驟。）
  - 行為測試的腳本執行：逾時時終止整個行程群組並設定 `WaitDelay`，背景子行程佔住輸出管線時測試也會在限定時間內結束。
  - `apps/backend/CLAUDE.md` 的版號規則：要 bump 的是「模板或正式參數檔」（和兩條 CD 的 `skip_notice_paths` 一致）；只改測試參數檔時以 Deploy Test 套用到測試環境，不必 bump 正式版號。
- 範圍外：
  - 第 1 項，Platform CD 不等 Go 端 `apps/backend-go/infra_contract_test.go` 的 API Gateway 路由檢查：要跨 Go 模組調整 Platform CI，屬於設計變更，維持後續事項。
  - 🟢 可選的 `backend_cd_test.go` 映像輸入計數測試（改成實際執行 `Validate inputs` 腳本）。

### PR #78 第三次 AI 審查的修正

PR #78 第三次推送（commit `bcd9c2e`）的 LKAIKit Review 確認上一輪 4 項已修正，另提出 5 項建議修正，使用者決定全部修正；之後每一輪審查若再有建議修正，照同樣方式查證後由使用者逐項決定。

- 範圍內：
  - 文件：`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md` 的「發版流程」，把「模板或參數檔有變動要 bump」改成「模板或正式參數檔」，並說明只改測試參數檔時以 Deploy Test 套用；`infra/README.md` 說 Platform CD 部署「API Gateway 的模板與兩個參數檔」的地方改成模板與正式參數檔。
  - 文件：`infra/README.md`「長期關閉：移除 AI 路由並發版」的步驟補上：同一個 PR 要一起更新會要求 AI 路由存在的一致性檢查（`platform` 的 `TestAPIGatewayAiResourcesExistInBothEnvironments` 等、Go 的 `apps/backend-go/infra_contract_test.go`；若一併移除 `AI_IMAGE_HOSTS`，還有 `shared` 對環境變數的檢查），把預期改成兩個環境都沒有這個入口，否則 Platform CI 會失敗、Platform CD 不會部署。
  - `platform` 的匯出名稱對照：export 給 API Gateway 匯入的輸出不可以帶 `Condition`（帶條件的輸出只在某些環境存在，名稱對照會誤以為每個環境都能匯入）；檢查邏輯改成回傳問題清單的函式，並以「只在測試環境提供的輸出」樣本測試。
  - 行為測試的腳本執行：不論腳本以 0 或非 0 結束、或逾時，回傳前都終止這次指令的行程群組，背景子行程不會殘留；Linux 上判斷行程是否已終止時，殭屍狀態（`/proc/<pid>/stat` 的狀態是 `Z`）視為已終止，避免在沒有 init 回收孤兒的容器裡誤判。
- 範圍外：
  - 第 1 項（Platform CD 不等 Go 端的 API Gateway 路由檢查）：審查仍標為未解決，使用者先前決定維持後續事項。
  - 公開入口偵測那則意見：任務 2.5 已修正（化簡後不是文字時回報錯誤），審查這一輪沒有重新判斷所以仍標為未解決，不另外處理。

### PR #78 第四次 AI 審查的修正

PR #78 第四次推送（commit `cc43f15`）的 LKAIKit Review 確認上一輪 5 項已修正，但審查本身沒有完成（第 2 段的回答被截斷，PR AI Review 的 check 失敗）；已完成的部分與被截斷的原始回答共提出 5 項建議修正，使用者決定修第 1、2、4、5 項，第 3 項留在後續事項。

- 範圍內：
  - 文件：`infra/README.md`「部署成功但功能壞掉」的回復程序，bump 要從目前已發布的版號（該發版線最新的 tag）往上，並確認新版號的 tag 還不存在；只 revert 再把 revert 後的版號加一，可能得到已發布過的版號（例如有問題的 commit 把 `1.0.0` 升成 `1.0.1`，revert 後回到 `1.0.0`，再加一又是 `1.0.1`），CD 會因 tag 已存在而略過，正式環境仍是有問題的版本。
  - 文件：Platform CD 部署失敗後的重試（design 的 Migration Plan 與 `infra/README.md` 的 Platform CD 說明）分成兩種：暫時性的失敗在原本的 run 選「Re-run failed jobs」（重跑使用原本的 commit 與 workflow 檔）；需要新 commit 的修正，若只動到 Platform CI 觸發路徑以外的檔案（例如 `.github/workflows/platform-cd.yml`、`.github/workflows/deploy-component.yml`），合併不會觸發 Platform CI，也就不會有 Platform CD，這時在同一個 PR bump `infra/platform/VERSION`（在觸發路徑內），合併後由新的 Platform CI 觸發 Platform CD 部署修正後的 commit。
  - `platform` 的匯出名稱對照：修正任務 2.7 過嚴的地方。帶 `Condition` 的輸出只有在名稱被 API Gateway 匯入時才回報問題；沒有被匯入的帶條件輸出（例如只給測試工具用的 export）不擋平台發版，但仍參與兩個提供方的名稱重複檢查。
  - 行為測試的腳本執行：stdout 與 stderr 各自有容量上限，超過時停止指令並讓測試以「輸出超過上限」失敗，不拿被截斷的內容做斷言。
- 範圍外：
  - 第 3 項，只改提供方（photo-resources 或 ai-parser）的 export 時，Backend CD 與 Backend Go CD 不等 `platform` 的名稱衝突檢查：和第 1 項同樣是「一條線的 CD 不等別條線的檢查」，要調整 CI 的組成，屬於設計變更，記在後續事項。
  - 第 1 項（Platform CD 不等 Go 端的 API Gateway 路由檢查）與公開入口偵測那則意見，處理方式同第三次審查。

### PR #78 第五次 AI 審查的修正

PR #78 第五次推送（commit `4043cce`）的四個 CI 與 PR AI Review 都是 success，LKAIKit Review 確認上一輪 5 項已修正，另提出 4 項建議修正；查證後都成立，使用者決定全部修正，並一併修正同型的 Backend Go CI 對 `apps/backend-go` 的測試。

- 範圍內：
  - 根套件的自測回到三條發版線的 CI：把共用函式搬到 `infra/contract` 根套件之後（決策「API Gateway 的一致性檢查拆成 platform 子套件」的「共用的輔助函式放在根套件」），公開入口偵測、刪除政策分類表等共用函式的自測只剩 Infra CI 會執行；Platform CD、Backend CD、Backend Go CD 只等各自的 CI，偵測器退化成一律回傳空清單時，現有模板的「不得有公開入口」測試仍會通過，部署關卡擋不住。改成 Platform CI 執行 `. ./platform`、Backend CI 執行 `. ./shared`、Backend Go CI 的契約測試執行 `. ./aiparser`（`.` 是根套件；三條 CI 的觸發路徑本來就包含根套件的檔案）。這是本 change 搬到根套件造成的回歸。
  - 停用 Go 的測試結果快取：Go 判斷能不能沿用上次的測試結果時，不會重新檢查模組以外的檔案（`cmd/go/internal/test` 的 `computeTestInputsID` 對模組外的檔案直接略過）；契約測試讀的模板、參數檔與 workflow 都在 `infra/contract` 模組以外。CI 以 `actions/setup-go` 還原 Go 的快取，Go 程式沒變、只改了模板時，`go test` 可能直接顯示上次的 `(cached)` 成功結果，新模板沒有真的被檢查，CD 卻照樣接著部署。四個 CI 的 `go test` 都加上 `-count=1`；Backend Go CI 對 `apps/backend-go` 的 `go test -race ./...` 也會讀 `infra/platform/api-gateway.yaml`（模組外），同型一併加上，並新增它的看守。文件裡給開發者在本機執行的指令也一併加上（本機一樣會沿用快取）。
  - CI 指令的看守：Supersedes 決策「PR #78 第二次 AI 審查的修正」中「指令逐字等於 `go test -race <套件>`」的規定，改為逐字等於 `go test -race -count=1 <套件…>`（套件依序列出，例如 `. ./platform`）；並且不再只看 job 裡第一個含 `go test` 的步驟，改成收集整個 job 所有步驟的 `go test` 指令，要求剛好一個，再檢查它的工作目錄與安裝 Go 的順序。
  - 公開入口偵測遇到沒有值的參數：`Principal`、`RouteKey` 化簡後若仍含有模板參數的 `${名稱}`（參數沒有預設值、參數檔也沒有給值），代表部署時沿用 stack 現有的值（`aws cloudformation deploy` 對沒給的參數沿用現值），測試無從得知是不是 `*`，改成回報錯誤；虛擬參數（`${AWS::AccountId}` 等）與資源的 `Ref`、`Fn::GetAtt` 不受影響。目前的模板沒有這種寫法，屬於潛在漏洞。（之後由決策「PR #78 第六次 AI 審查的修正」改為：只有參數檔明確給值的參數才算有值，只有模板預設值的參數也回報錯誤。）
- 範圍外：
  - 先前留在後續事項的兩項（Platform CD 不等 Go 端的 API Gateway 路由檢查；提供方的 CD 不等 `platform` 的名稱衝突檢查）維持不變。

### PR #78 第六次 AI 審查的修正

PR #78 第六次推送（commit `33a4b54`）的四個 CI 與 PR AI Review 都是 success，LKAIKit Review 確認上一輪 4 項已修正，另提出 3 項建議修正與 2 項可選優化；使用者決定修正第 1、2 項與兩項可選優化，第 3 項不改。

- 範圍內：
  - 公開入口偵測只接受參數檔明確給的值：Supersedes 決策「PR #78 第五次 AI 審查的修正」中「參數沒有預設值、參數檔也沒有給值才回報」的規則。`aws cloudformation deploy` 更新既有 stack 時，參數檔沒有給的參數一律沿用 stack 現有的值（AWS CLI `merge_parameters` 對不在 `--parameter-overrides` 的參數設定 `UsePreviousValue`），模板的 `Default` 只在第一次建立 stack 時使用，所以預設值不能證明正式環境的實際值。檢查 `Principal`、`RouteKey` 時改用只含參數檔值（`EnvironmentView.Given`）的化簡結果，引用只有預設值的參數也回報錯誤，要求在參數檔明確給值。其他一致性檢查沿用預設值的做法不變（範圍外）。
  - 部署關卡的必要檢查不得被略過或放行失敗：三條發版線 CI（Platform CI、Backend CI、Backend Go CI）中，CD 依賴的檢查 job（看守已經驗證的模板 lint 與契約測試 job，以及 Backend Go CI 對 `apps/backend-go` 的測試 job）不得有 job 層級的 `if`、`continue-on-error`，也不得 `needs` 其他 job（被依賴的 job 若被略過，這個 job 也會被略過，workflow 卻仍然成功）；這些 job 裡執行檢查的步驟（`cfn-lint`、`go test`）不得有 `if` 與 `continue-on-error`。Infra CI 的同一類 job 一併套用（看守共用同一個檢查）。以反例測試涵蓋：步驟 `if: github.event_name == 'pull_request'`、步驟 `continue-on-error: true`、job 層級 `if`、job 層級 `continue-on-error`、job 有 `needs`。
  - 文件：`infra/README.md` 的部署 workflow 一覽改成直接列出兩種允許的模板位置（`infra/<檔名>.yaml` 與 `infra/platform/<檔名>.yaml`），與 `deploy-component.yml` 的 `STACK_PATTERN` 一致；design 的本機驗收指令對 `apps/backend-go` 加上 `-race -count=1`。
- 範圍外（不採納）：
  - 第 3 項，行為測試以開發者的本機權限執行 workflow 腳本：對 PR 執行 `go test` 本來就會以同樣的權限執行 PR 裡的 Go 測試程式，惡意的 PR 改任何 `_test.go` 就能做到同樣的事，把 workflow 腳本另外隔離不會降低風險；CI 上則在 GitHub 提供的 runner 執行，fork 的 PR 拿不到 secrets。審查不受信任的 PR 時，本來就不應在本機直接執行它的測試。
  - 先前留在後續事項的兩項維持不變。

### PR #78 第七次 AI 審查的修正

PR #78 第七次推送（commit `7d8a4df`）的四個 CI 與 PR AI Review 都是 success，LKAIKit Review 確認上一輪 2 項已修正，另提出 7 則建議修正（其中 2 則是同一件事）；使用者決定修正同版號競爭以外的 5 項，同版號競爭另開 change（見後續事項），並由主對話在 PR 上回覆第六次審查不採納那則意見的理由後 resolve。

- 範圍內：
  - 公開入口偵測拒絕動態參照：`Principal`、`RouteKey` 化簡後的文字含有 CloudFormation 動態參照（`{{resolve:`，例如 `{{resolve:ssm:…}}`、`{{resolve:secretsmanager:…}}`）時回報錯誤：部署時才會換成參數儲存區或 Secrets Manager 的值，離線無法確認是不是 `*`。
  - 映像輸入計數改以實際執行驗證：`deploy-component.yml` 驗證輸入的步驟以 for 迴圈計算填了幾個映像輸入，原本的測試只靜態確認有迴圈、初始值與 `-n` 判斷，沒有確認判斷成立時真的會累加。改成取出該步驟的 `run` 腳本，以三個映像輸入的八種填寫組合實際執行：都不填與都填時通過計數檢查，只填一或兩個時以「三個都填或三個都不填」的訊息失敗。
  - `go test` 步驟的 `run` 只能有那一個指令：只比對從 `run` 抽出的 `go test` 參數，看不到周圍的 shell 控制流程；在指令前加 `exit 0`、在後面加 `|| true` 或 `; true`，看守仍會通過，main 上卻沒有測試真的決定步驟的結果。改成要求這些步驟的 `run`（去掉前後空白、把反斜線續行接回一行之後）逐字等於預期的指令。
  - 工作目錄一律以實際生效的值判斷：步驟沒有寫 `working-directory` 時，會繼承 job 或 workflow 層級的 `defaults.run.working-directory`；Platform CI 的模板 lint 與契約測試、Backend CI、Backend Go CI 的契約測試與 Infra CI 的看守原本只看步驟自己的欄位，改用 3.11 新增的實際工作目錄判斷，並以「只有 workflow 層級設了預設目錄」的反例測試。
  - 第一次交接的變更集預覽：Migration Plan 加入合併前由使用者執行的「只建立、不執行」變更集預覽，必須是沒有變更才合併（任務 5.2 的合併前步驟）。
  - 部署失敗後的回復先確認 stack 狀態：Migration Plan 與 `infra/README.md` 的部署失敗處理，改成重試或提交修正之前先確認 stack 狀態，`UPDATE_ROLLBACK_FAILED` 時先排除原因並以 `continue-update-rollback` 完成回滾、確認正式 API 可用。
- 範圍外：
  - 同版號發版的競爭：共用部署 workflow 既有的行為，三條線都有，修法要改 `delivery-pipelines` spec，另開 change（見後續事項）。
  - 先前留在後續事項的兩項維持不變。

### PR #78 第八次 AI 審查的修正

PR #78 第八次推送（commit `198b2ec`）的四個 CI 與 PR AI Review 都是 success，LKAIKit Review 確認上一輪 6 項已修正，另提出 7 項建議修正（其中幾項是上一輪修正本身帶進來的）；使用者決定全部修正。

- 範圍內：
  - 部署失敗後的狀態判斷：修正第七次審查的文件寫得過嚴的地方。失敗發生在更新開始之前（取得憑證、建立變更集時）stack 會維持 `UPDATE_COMPLETE`，不會進入 `UPDATE_ROLLBACK_COMPLETE`；兩種狀態都可以再更新，只有 `*_IN_PROGRESS` 要等、`UPDATE_ROLLBACK_FAILED` 要先處理。`infra/README.md` 與 Migration Plan 的指令一併指定 `--region ap-northeast-1`。
  - 交接預覽指向正確的 stack：Migration Plan 的變更集預覽明確指定正式 profile 與 `--region ap-northeast-1`，先以 `describe-stacks` 核對 `StackId` 的帳號與區域，之後的預覽、查看與刪除變更集都用同一組設定。
  - 公開入口偵測不把 SSM 型別參數的鍵當成值：型別是 `AWS::SSM::Parameter::Value<…>` 的參數，參數檔給的是 Parameter Store 的鍵，部署時 `Ref` 才換成實際值；檢查 `Principal`、`RouteKey` 時把這類參數視為沒有值，回報無法離線確認（`Ref` 與 `Fn::Sub` 都涵蓋）。
  - CI 看守的細節：`go test` 指令不符時的錯誤訊息也經過數字遮蔽；`normalizeRun` 依 bash 的行為把「反斜線加換行」直接刪除、不補空格，分詞只把空格與 tab 當成分隔；Infra CI 的 `cfn-lint` 步驟也比對 `run` 全文。
  - 行為測試清理行程群組時不再依可能被重用的代號送訊號：先啟動一個不會自己結束的監督行程當群組 leader，指令加入它的群組；指令結束後終止整個群組，再回收監督行程。leader 還沒被回收前，群組代號不會被系統重用，所以不會誤殺其他群組；只依先前記錄的子行程代號補送 SIGKILL 的做法拿掉，改成只回報。
- 範圍外：
  - 同版號發版的競爭與先前留在後續事項的兩項維持不變。

### PR #78 第九次 AI 審查的修正

PR #78 第九次推送（commit `3f275cd`）的四個 CI 都是 success；PR AI Review 是 failure：LKAIKit 的主要供應商（Anthropic API）回報額度不足，三段都改用備用的 codex 送審，第 3 段的回答被截斷、格式不合格，整體結論是「審查不完整」。完成的兩段確認上一輪 6 項已修正並收掉討論串，另提出 4 項建議修正；第 3 段的原始回答另有 2 項，並判定交接預覽已修正、但行內指令範例仍省略 profile 與區域。使用者決定修 1–4 與 7，5、6 不改。

- 範圍內：
  - 公開入口偵測不把資源的值當成文字：`Principal`、`RouteKey` 化簡後留下的 `${名稱}`，除了 `AWS::` 開頭的虛擬參數（帳號、區域、分割區等，值固定且不會是 `*` 或萬用路由），其餘（資源的 `Ref`、`Fn::GetAtt` 的 `${資源.屬性}`）都回報無法確認；沒有值的參數維持原本的專屬訊息。
  - 部署映像的四個步驟（下載、載入、登入 ECR、推送）的 `if` 逐字等於「有映像」的條件，和 build 的步驟一樣，多加 `&& false` 之類的條件會被看守擋下。
  - `go test` 看守一併檢查 `GOFLAGS`：四個 CI 的測試 job 所在的 workflow、job 與步驟的 `env` 都不能設定 `GOFLAGS`，job 裡的步驟也不能寫入它（例如寫進 `$GITHUB_ENV` 或 `go env -w`）；否則指令逐字正確，`-run=^$` 之類的設定仍會讓測試不執行。
  - 略過發版的報告步驟補「正式參數檔在 tag 與被檢查的 commit 之間有變更」的行為測試，確認它回報 1 個 commit、另兩個路徑沒有變更。
  - Migration Plan 第 2 步的行內指令範例都寫出 `--profile` 與 `--region ap-northeast-1`，查看與刪除變更集的指令也寫出 `--change-set-name`。
- 範圍外（不改，理由回覆在討論串或記在這裡）：
  - 匯入比對不分環境（第 5 項）：API Gateway 模板目前沒有帶條件的資源或匯入，這個情境不存在；而且它只會讓 CI 誤判失敗、不會讓問題通過，等真的需要只在測試環境匯入時再處理。
  - 讀版號改用 sed 後會接受引號後有多餘文字的無效 TOML（第 6 項，第 3 段原始回答）：Backend CI 在 `apps/backend` 以 `uv sync --locked` 嚴格解析 `pyproject.toml`，無效的 TOML 會讓 Backend CI 失敗，Backend CD 只在 Backend CI 成功後執行，所以進不到部署。
  - LKAIKit 的 Anthropic API 額度由使用者處理；額度不足時下一輪審查仍會改用備用供應商。

### PR #78 第十次 AI 審查的修正

PR #78 第十次推送（commit `11defed`）的四個 CI 與 PR AI Review 都是 success（LKAIKit 的主要供應商額度仍不足，三段都由備用的 codex 完成），確認上一輪 3 項已修正，另提出 8 項建議修正；使用者原本決定修 1、2、3、5、6、8，4、7 不改，之後依決策「PR #78 的合併門檻」改為只修 1、2、8，3、5、6 移到後續事項。

- 範圍內：
  - 部署失敗後的狀態判斷再放寬到所有可以更新的穩定狀態：`CREATE_COMPLETE`、`UPDATE_COMPLETE`、`UPDATE_ROLLBACK_COMPLETE`、`IMPORT_COMPLETE`、`IMPORT_ROLLBACK_COMPLETE` 都可以重試（建立或匯入後沒更新過的 stack，更新前就失敗時會停在 `CREATE_COMPLETE` 或 `IMPORT_COMPLETE`）；`ROLLBACK_COMPLETE` 是建立失敗，不能更新。`infra/README.md` 與 Migration Plan 一併修改。
  - 公開入口偵測：`AWS::ApiGatewayV2::Route` 的 `RouteKey` 等於 `$default`（接收所有沒命中其他路由的請求）也算公開入口，和 `ANY ` 開頭的路由一樣。
  - Migration Plan 第 5 步的回復指令都寫出 `--profile` 與 `--region`，沿用第 2 步核對過的正式帳號。
- 範圍外（不改，理由回覆在討論串並記在這裡）：
  - 第 3（必要步驟的訊息遮蔽步驟名稱的數字）、5（映像輸入完整但與 stack 不相容的兩個行為測試反例）、6（必要檢查 job 的 checkout 只能測觸發的 commit）項：屬於看守加強與測試補強，依決策「PR #78 的合併門檻」移到後續事項。
  - 必要步驟生效的 `shell`（第 4 項）：要刻意寫成 `bash -n {0}` 這類只檢查語法的設定才會讓指令不執行，不是會不小心發生的改動；看守的目標是擋下不小心的漂移，這一項記成已知限制。
  - 逐行讀版號遇到三引號多行字串（第 7 項）：讀不到版號或讀到多行時，版號步驟的 `X.Y.Z` 格式檢查都會在建置映像前明確失敗，不會讀錯版號；`apps/backend/pyproject.toml` 目前也沒有多行字串。和第九次審查第 6 項的理由相同。

### PR #78 的合併門檻

Supersedes：決策「PR #78 第十次 AI 審查的修正」原本列入範圍內的第 3、5、6 項（任務 3.20、3.21、3.22 在完成前取消），改列後續事項。

PR #78 的 AI 審查跑了十輪，每輪 4–8 項建議修正，沒有收斂：每輪的修正本身增加新的審查範圍（PR 已有 68 個檔案），部分項目是前一輪修正帶進來的，而「CI 看守能不能被刻意的設定繞過」沒有盡頭。使用者決定之後套用合併門檻。

- 本 PR 只修會讓平台發版線部署錯誤、或維運照著文件做會出事的問題（例如部署失敗後的狀態判斷、回復指令指向錯誤的帳號、公開入口漏判）。
- 看守再加強、測試覆蓋補強、訊息細節等，記進「後續事項」的看守補強清單，不在本 PR 逐輪修正；之後的 AI 審查提出這類項目時，同樣直接記進清單，在討論串回覆移到後續後 resolve。
- 5.1 的完成條件不變（四個 CI 通過、PR AI Review 沒有擋合併的問題），「擋合併的問題」以這個門檻判斷：AI 審查只剩看守補強這類項目時，由使用者決定是否結束審查循環並勾選 5.1。

### PR #78 第十一次 AI 審查的修正

PR #78 第十一次推送（commit `c279dce`）的四個 CI 與 PR AI Review 都是 success，確認上一輪 2 項已修正，另提出 6 項建議修正；上一輪第 8 項（回復步驟的 profile）只改了狀態查詢，`continue-update-rollback` 的行內範例仍沒有 profile。依決策「PR #78 的合併門檻」分類，使用者決定修 A、B 並補完第 8 項，C–F 列進後續事項。

- 範圍內（會影響維運）：
  - A：映像 artifact 只保留 1 天（`deploy-component.yml` 的 `retention-days: 1`）。Python 或 Go 的 `deploy` 失敗後，若距離 build 超過 1 天才重試，「Re-run failed jobs」不會重跑已成功的 build，deploy 會在下載映像時失敗；`infra/README.md` 的重試說明改成：沒超過 1 天可用「Re-run failed jobs」，超過 1 天（或下載映像失敗）時確認這個候選版本仍要部署後選「Re-run all jobs」重新產生 artifact；只有 `release` 失敗時重跑失敗的 job 即可；平台線沒有映像，不受影響。
  - B：第一個平台版本 `platform-v1.0.0` 出問題時，不能整筆 revert 首次發版的 commit（會連 `infra/platform/VERSION`、Platform CI 與 Platform CD 一起移除，之後的修正不會由 Platform CD 部署）；`infra/README.md`「平台的緊急回復」的第一版限制補上讓 `main` 跟上的做法：保留平台的 workflow 與新路徑，把 `backend-v2.0.2` 的 API Gateway 模板內容放回 `infra/platform/api-gateway.yaml`，確認正式參數檔後調升 `infra/platform/VERSION`，由 Platform CI／CD 部署。
  - 第 8 項補完：Migration Plan 第 5 步的 `continue-update-rollback` 行內範例寫出 `--profile`、`--region`、`--stack-name` 與正式執行角色。
- 範圍外（列進後續事項的 CI 看守補強清單，討論串回覆移到後續後 resolve）：
  - C：必要步驟生效的 `shell`（與第十次第 4 項相同）。
  - D：Platform CD 的 `workflow_run` 依名稱選取來源，只檢查兩份後端 CI 不叫 `Platform CI`，沒有掃描全部 workflow。
  - E：平台拒絕映像輸入的看守訊息會印出誤填的 `ecr_repository` 值（可能含帳號 ID）。
  - F：讀版號的 sed 在「真正的版號寫成單引號、`[project]` 裡的多行字串又有一行雙引號的 `version = "…"`」時會讀出錯誤的版號並通過格式檢查；第十次決策寫的「會明確失敗、不會讀錯版號」沒有涵蓋這種寫法，在此更正。`uv version --bump` 一律寫雙引號、`apps/backend/pyproject.toml` 沒有多行字串，要刻意這樣寫才會發生，列為已知限制。
- 審查循環的停止條件（使用者決定）：這輪推送後四個 CI 通過，而且下一輪 AI 審查沒有部署或維運面的問題時，把其餘項目記進後續清單、回覆討論串後直接勾選 5.1，不再逐項詢問。

### PR #78 第十二次 AI 審查的修正與審查循環的結束

PR #78 第十二次推送（commit `9bf844d`）的四個 CI 與 PR AI Review 都是 success，確認上一輪 A、B 已修正，另提出 7 項：4 項與後續清單已有的項目相同（步驟名稱遮蔽、必要步驟的 `shell`、映像輸入反例、sed 讀版號），已回覆並 resolve；3 項是新的維運文件問題。使用者決定修 1、2，3 列後續，並在這輪推送後四個 CI 通過就勾選 5.1，不再等下一輪 AI 審查（取代決策「PR #78 第十一次 AI 審查的修正」的停止條件）。

- 範圍內：
  - 1：`infra/README.md` 發版檢查清單的「合併後、bump 版號之前在 `main` 手動執行 Deploy Test」只在目前宣告的版號已有對應 tag 時成立：CD 判斷的是 tag 是否存在，上一次部署失敗而還沒有 tag 時，合併後 CI 成功就會觸發正式部署，等不到預演。清單寫明這個前提，沒有 tag 時只能在合併前用分支的模板預演。
  - 2：Migration Plan 第 3 步的漂移偵測改成先記下 `StackDriftDetectionId`、輪詢到 `DETECTION_COMPLETE` 才查看資源差異，並沿用第 2 步的 profile、區域與 stack；第 5 步的 `describe-stack-events` 也寫出完整指令。
- 範圍外：
  - 3：緊急回復的指令區塊沒有 `set -euo pipefail`，`aws cloudformation deploy` 失敗後最後的 `rm -rf` 仍會執行。`aws` 會在畫面印出失敗訊息，不會無聲失敗；Python、Go 的緊急回復在 `main` 上本來就是同樣的寫法。列進後續事項，四個緊急回復段落一起改。
- 審查循環到此結束：之後 AI 審查的新意見一律記進後續事項，不在本 PR 修正。

### 封存前補上 spec 情境的前提

PR #78 合併、任務 5.2 驗收通過後，封存前處理 AI 審查循環結束後提出、移到後續的 spec 寫法項目（spec 情境的 GIVEN 少了實作本來就依賴的前提），因為封存會把 delta spec 併進主 spec，之後再改要另開 change：

- 共用部署 workflow 先判斷 tag 是否存在，存在就略過、不再比對版號，所以「舊版提交應失敗」的情境要加上「舊版號沒有 tag」（`backend-v1.6.2`、`platform-v1.0.1`），「未 bump 就略過」的情境要加上「目前版號已有 tag」（Python 的 Skip an unchanged backend version、Go 的 Skip an unchanged Go version 與 Report unreleased Go source changes）；略過報告比較的是 tag 以來的整段歷史，所以 Skip an unchanged platform version 加上「tag 以來沒有 commit 改過 `infra/platform/`」。
- 只補前提，不改情境名稱、WHEN、THEN 與 Example；實作與測試的行為本來就符合，不需要程式變更，也沒有新任務。
- 範圍外：其餘移到後續的項目記在「後續事項」。

## Implementation Contract

**行為（合併後）**

- Platform CI：
  - 觸發路徑（`push` 與 `pull_request` 相同，順序也相同）：`infra/platform/**`、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`、`infra/contract/platform/**`、`infra/contract/*.go`、`infra/contract/go.mod`、`infra/contract/go.sum`、`.github/workflows/platform-ci.yml`；另有 `workflow_dispatch`。
  - workflow 權限 `contents: read`，checkout 都是 `persist-credentials: false`，沒有任何寫入或 AWS 權限。
- Platform CD（`platform-v` tag 不存在時）：
  - build job 驗證輸入、確認版號等於 `origin/main` 宣告的版號，不建置映像（Build Docker image、Save image to a file、Upload image artifact 三個步驟顯示 skipped）。
  - deploy job 以 `naver-deploy-prod` 與 `naver-cfn-exec-prod` 執行 `aws cloudformation deploy --stack-name prod-api-gateway --template-file infra/platform/api-gateway.yaml --parameter-overrides file://infra/params/prod-api-gateway.json ... --no-fail-on-empty-changeset`；下載、載入映像、登入 ECR、推送映像四個步驟顯示 skipped。
  - release job 建立 `platform-v<版號>` 的 tag 與標題「Platform v<版號>」的 Release，Release Notes 涵蓋 `infra/platform`、`infra/params/prod-api-gateway.json`、`infra/params/test-api-gateway.json`。
- Platform CD（tag 已存在時）：結論 success，notice 依序是「`platform-v<版號>` 已經發布…以下逐一列出…」、`infra/platform`、`infra/params/prod-api-gateway.json` 各一行；deploy 與 release 為 skipped。
- Backend CD：要部署時只更新 `prod-photo-resources`；略過時 notice 列出三個路徑。
- 三條發版線略過時：`origin/main` 宣告的版號沒有 tag，build job 的 `Warn if main's version is unreleased` 步驟輸出一行 `::warning::`；有 tag 則這個步驟沒有輸出。這個步驟的結論一律是 success。
- Backend CI：只改 API Gateway 模板或它的參數檔時不觸發。

**介面**

- 共用部署 workflow `.github/workflows/deploy-component.yml`（由 `deploy-backend-component.yml` 改名，見決策「共用部署 workflow 改名為 deploy-component.yml」；`name: Deploy Component`，映像 artifact 是 `component-image`）：
  - `dockerfile_path`、`build_context`、`ecr_repository` 為 `required: false`、`default: ""`，說明改成「選填，三個都填或都不填」。檔頭與 `stacks` 的說明改寫：stack 可以都不接收映像（沒有映像時必須都不接收），模板可以放在 `infra/platform/`。
  - Validate inputs 步驟：
    - 三個映像輸入填寫的數量只能是 0 或 3，否則 `::error::` 並失敗。
    - 3 個時沿用現有的格式與檔案存在檢查，並要求至少一個 stack 接收映像。
    - 0 個時跳過那三項檢查，並要求沒有任何 stack 接收映像。
    - 模板欄位的正規表示式只允許 `infra/` 根目錄或 `infra/platform/`（白名單）；`infra/params/x.yaml`、`infra/contract/x.yaml`、`infra/<其他>/x.yaml` 都不接受。
  - 建置與傳遞映像的步驟以「沒有略過而且有映像」為條件；deploy job 下載、載入映像、登入 ECR、推送映像的步驟以「有映像」為條件。更新 stack 的迴圈不變（沒有 stack 接收映像時不會用到映像位置）。
  - Extract version and check release tag 步驟：關卡邏輯不變，`read_version` 的 pyproject 分支從 `python3` 的 `tomllib` 改成和 deploy 相同的 sed；檔頭與 deploy 步驟前「build 的 tomllib 連單引號都讀得懂」的註解改寫。
  - 新步驟 `Warn if main's version is unreleased`：排在 Report skipped release 之後、映像步驟之前，`if: steps.version.outputs.skip == 'true'`；環境變數 `VERSION_FILE`、`VERSION_FORMAT`、`TAG_PREFIX` 取自輸入；自己定義一份 `read_version`（三份逐字相同，見決策「三份 read_version 統一用 sed 讀版號」）；`git show "origin/main:${VERSION_FILE}"`、`read_version`、`git rev-parse` 只出現在 `if` 的條件裡；沒有 `exit` 指令，不設 `continue-on-error`。
  - warning 的文字：main 的版號沒有 tag 時寫出 main 宣告的版號、缺少的 tag 名稱，以及「如果 main 最新 commit 的 CI 還在執行，或有正在執行、等待中的 CD run，等它們跑完再確認；都沒有的話，到 Actions 頁面找到被取消或失敗的 CD run 重跑」；讀不到合法版號時寫出版號檔路徑與「無法確認 main 宣告的版號是否已經發布」。
  - deploy job 持有 OIDC 時允許的 docker 指令清單不變。
- `.github/workflows/platform-cd.yml`：輸入 `component_name: Platform`、`version_file: infra/platform/VERSION`、`version_format: plain-text`、`tag_prefix: platform-v`、`aws_region: ap-northeast-1`、`stacks` 一行 `prod-api-gateway|infra/platform/api-gateway.yaml|infra/params/prod-api-gateway.json|`、`release_notes_paths` 三行、`on_tag_exists: skip`、`skip_notice_paths` 兩行（`infra/platform`、`infra/params/prod-api-gateway.json`）；以指名方式傳入和 Backend CD 相同的五個 secret；呼叫 job 的權限 `contents: write`、`id-token: write`。
- `.github/workflows/backend-cd.yml`：`stacks` 一行（photo-resources）、`release_notes_paths` 四行、`skip_notice_paths` 三行；檔頭與註解改成「更新正式 stack」單數，並說明 API Gateway 由 Platform CD 部署。
- `.github/workflows/backend-ci.yml`：兩組觸發路徑都是 `apps/backend/**`、`infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`、`infra/params/test-photo-resources.json`、`infra/contract/shared/**`、`infra/contract/*.go`、`infra/contract/go.mod`、`infra/contract/go.sum`、`.github/workflows/backend-ci.yml`；模板檢查 job 只 lint `infra/photo-resources.yaml`，照樣執行 `go test -race -count=1 . ./shared`（根套件與 `shared` 子套件）。
- `.github/workflows/backend-go-ci.yml`、`.github/workflows/deploy-test.yml`、`.github/workflows/infra-ci.yml`：只改模板路徑與 cfn-lint 範圍（見決策）。
- 一致性檢查：
  - `infra/contract/platform`：`doc.go`（由 Platform CI 執行）、`paths.go`（`APIGatewayTemplate = "infra/platform/api-gateway.yaml"`，另記對照測試要讀的 `PhotoResourcesTemplate = "infra/photo-resources.yaml"`，以及對照測試扣掉 AI 解析器輸出的名稱時要讀的 `AIParserTemplate = "infra/ai-parser.yaml"`）、API Gateway 的檢查、只涵蓋 API Gateway 模板與兩個參數檔的公開入口、帳號識別值、AI 開關檢查（`TestPlatform` 開頭），以及 `helpers_test.go`；刪除政策分類表與 `TestDeletionClassificationTable` 不在 `platform`，依下面根套件那一點只在根套件 `infra/contract` 留一份（`deletion.go`、`deletion_test.go`）。既有的 `spectra-scenario` 標註隨測試一起搬。
  - `platform` 的對照測試：API Gateway 模板匯入的每個名稱，扣掉 AI 解析器模板輸出的名稱後，都必須是 photo-resources 模板輸出的 export 名稱（兩邊都寫成 `${Environment}-<名稱>`），而且 photo-resources 輸出的 `PythonFunctionArn` 確實被匯入。
  - `infra/contract/shared`：只留 photo-resources 的檢查，三個「涵蓋兩份模板」的檢查只剩 photo-resources 與它的兩個參數檔；`doc.go` 改寫。
  - 根套件 `infra/contract`：新增非測試檔，提供 `shared` 與 `platform` 共用的模板取值與化簡、公開入口與帳號識別值偵測，以及唯一一份刪除政策分類表與分類檢查（不 import `testing`）；`shared`、`platform`、`aiparser` 的 `helpers_test.go` 改用它們，偵測與分類的自我測試只在根套件留一份。三個子套件原有的檢查結果與 `spectra-scenario` 標註不變。
  - `infra/contract/doc.go`：子套件清單加上 `platform`（由 Platform CI 執行），`shared` 改成只有 photo-resources。
  - `infra/contract/workflows`：新增 Platform CI、Platform CD 的看守測試（比照 Backend Go CI／CD 的測試：觸發與設定、concurrency group 獨立、來源條件、呼叫的輸入、沒有映像輸入、stack 清單與參數檔對得上模板、略過說明的每個路徑都在 Release Notes 路徑內、Platform CI 涵蓋每個 Release Notes 路徑、權限）；三個呼叫端傳入相同區域；三個 CI 的 cfn-lint 版本相同；共用部署 workflow 的映像可選與 warning 步驟、三份 `read_version` 逐字相同（版號步驟的看守測試只改「用 `tomllib` 讀版號」那一項）；Backend CD、Backend CI、Backend Go CI、Deploy Test、Infra CI 的預期值改成新路徑與新清單。`backend_cd_test.go` 的 `backendSharedTemplates` 同時是 Backend CI 的 lint 範圍與 Backend CD 能部署的模板，兩邊在同一個任務一起縮成 photo-resources。
  - `infra/contract/workflows` 的行為測試（見決策「兩個略過步驟以行為測試實際執行腳本」）：warning 步驟涵蓋 `main` 的版號沒有 tag（spec 的 Example「Main declares 2.0.3 after backend-v2.0.2」）、已有 tag、版號檔讀不到或不是三段版號三種情況，pyproject（`apps/backend/pyproject.toml`、`backend-v`）與純文字（`infra/platform/VERSION`、`platform-v`）兩種版號檔都涵蓋；略過說明步驟涵蓋 Example「Template changed after backend-v2.0.2」（一行「已經發布」的 notice，接著三個路徑各一行，只有 `infra/photo-resources.yaml` 是 1 個 commit 的變更）。
- 文件：根目錄 `CLAUDE.md` 的版號表加入 `platform | infra/platform/VERSION | platform-v<version> | Skip（notice）`；`README.md`、`infra/README.md`、`apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend-go/README.md` 改成新路徑與新分工。除了路徑，`infra/README.md` 有幾節要改的是內容：
  - 「Backend CD：用 CloudFormation 部署正式環境」：deploy 與 release 的說明、對照表改成只更新一個 stack，新增 Platform CI／Platform CD 的說明。
  - 「兩條發版線的部署順序」：改成三條線，加上 Python 路由的例子（先 bump 後端版號部署 handler，確認成功後再以另一個 PR bump 平台版號加路由）。
  - 「緊急回復（Python）」：只更新 `prod-photo-resources`，不再碰 `prod-api-gateway`（`backend-v` tag 的樹之後沒有 API Gateway 模板，它的平台模板也可能含有尚未發版的平台變更）。
  - 新增平台的緊急回復：取前一個 `platform-v` tag 的 `infra/platform/api-gateway.yaml` 與 `infra/params/prod-api-gateway.json` 更新 `prod-api-gateway`；`platform-v1.0.0` 之前沒有平台 tag，要退回只能取 `backend-v2.0.2` 的 `infra/api-gateway.yaml`。
  - 「AI 費用的緊急關閉」：長期關閉的步驟改成 bump `infra/platform/VERSION`，由 Platform CD 部署；若一併移除 Python 的 `AI_IMAGE_HOSTS`（在 `infra/photo-resources.yaml`），另外 bump 後端版號。
  - 「發版檢查清單」：合併前的版號項目分成後端與平台兩條，CI 清單加上 Platform CI；合併後加上 Platform CD 與 `platform-v` tag，「兩個正式 stack」「兩個 CD」「兩個呼叫端」改成實際的數量，拿掉「`prod-photo-resources` 成功而 `prod-api-gateway` 失敗時重跑同一個 run」。
  - export 表、workflow 一覽、一致性檢查表，以及「較新版號的 CD run 若被取消」那一項：提到 Platform CD、新的 warning 與誤報的判斷方式（先看 main 最新 commit 的 CI 與等待中的 CD run），並保留「合併 bump 版號的 PR 之後確認 tag」的手動檢查。
  - `apps/backend/CLAUDE.md`：「共用模板或其參數檔有變動要 bump `pyproject.toml`」只剩 photo-resources；API Gateway 的變更改 bump `infra/platform/VERSION`；新增或調整路由要改兩個檔案、bump 兩個版號，並照上面的順序分成兩個 PR。要 bump 的是模板或正式參數檔，只改測試參數檔時以 Deploy Test 套用，不必 bump（見決策「PR #78 第二次 AI 審查的修正」）。
- 一致性檢查與看守測試的補強（見決策「PR #78 第二次 AI 審查的修正」）：
  - 根套件的公開入口偵測：`Principal`、`RouteKey` 化簡後不是文字時回傳錯誤。
  - `platform` 的匯出名稱對照：photo-resources 與 ai-parser 的匯出名稱有交集時失敗，列出名稱與兩邊的輸出名稱。
  - `infra/contract/workflows`：四個 CI 的 `go test` 看守共用一個「指令逐字等於 `go test -race -count=1 <套件…>`」的檢查（第五次 AI 審查前是 `go test -race <套件>`），並收集整個 job 所有步驟的 `go test`，要求剛好一個；行為測試的腳本逾時時終止整個行程群組，並以 `WaitDelay` 限制等待輸出管線的時間。
- 第三次 AI 審查的補強（見決策「PR #78 第三次 AI 審查的修正」）：
  - `platform` 的匯出名稱對照：被匯出的輸出帶 `Condition` 時回報問題。
  - 行為測試的腳本執行：任何結束方式都在回傳前終止這次指令的行程群組；Linux 上殭屍行程視為已終止。
- 第四次 AI 審查的補強（見決策「PR #78 第四次 AI 審查的修正」）：
  - `platform` 的匯出名稱對照：帶 `Condition` 的輸出只有被 API Gateway 匯入時才回報。
  - 行為測試的腳本執行：stdout 與 stderr 各自有容量上限，超過時停止指令並回報錯誤。
  - `infra/README.md` 的回復程序從已發布的版號往上 bump；Platform CD 部署失敗後的重試分成重跑原 run 與新 commit 兩種，只動觸發路徑以外的檔案時要一併 bump 平台版號。
- 第五次 AI 審查的補強（見決策「PR #78 第五次 AI 審查的修正」）：
  - CI：Platform CI 執行 `go test -race -count=1 . ./platform`、Backend CI 執行 `go test -race -count=1 . ./shared`、Backend Go CI 的契約測試執行 `go test -race -count=1 . ./aiparser`、Infra CI 執行 `go test -race -count=1 ./...`、Backend Go CI 對 `apps/backend-go` 執行 `go test -race -count=1 ./...`。
  - 看守：共用檢查要求指令逐字等於 `go test -race -count=1 <套件…>`，並收集整個 job 所有步驟的 `go test`，要求剛好一個。
  - 公開入口偵測：`Principal`、`RouteKey` 化簡後仍含沒有值的模板參數時回報錯誤。
- 第六次 AI 審查的補強（見決策「PR #78 第六次 AI 審查的修正」）：
  - 公開入口偵測：只有參數檔明確給值的參數才算有值，引用只有模板預設值的參數也回報錯誤。
  - CI 看守：部署關卡依賴的檢查 job 不得有 `if`、`continue-on-error`、`needs`，執行 `cfn-lint`、`go test` 的步驟不得有 `if`、`continue-on-error`。
  - 文件：部署 workflow 一覽列出兩種允許的模板位置。
- 第七次 AI 審查的補強（見決策「PR #78 第七次 AI 審查的修正」）：
  - 公開入口偵測：`Principal`、`RouteKey` 含 `{{resolve:` 動態參照時回報錯誤。
  - 映像輸入計數：以八種填寫組合實際執行驗證輸入的腳本。
  - CI 看守：`go test` 步驟的 `run` 逐字等於預期指令；工作目錄一律以實際生效的值（含 job 與 workflow 層級預設值）判斷。
  - 文件：部署失敗後先確認 stack 狀態；第一次交接合併前預覽變更集。
- 第八次 AI 審查的補強（見決策「PR #78 第八次 AI 審查的修正」）：
  - 公開入口偵測：`AWS::SSM::Parameter::Value<…>` 型別的參數視為沒有值。
  - CI 看守：指令不符的訊息遮蔽數字；續行依 bash 行為接回；Infra CI 的 `cfn-lint` 比對 `run` 全文。
  - 行為測試：以監督行程維持群組，終止群組後才回收。
  - 文件：`UPDATE_COMPLETE` 與 `UPDATE_ROLLBACK_COMPLETE` 都可以再更新（第十次審查再擴大為所有可以更新的穩定狀態，見下方）；指令指定區域，交接預覽先核對 `StackId`。
- 第九次 AI 審查的補強（見決策「PR #78 第九次 AI 審查的修正」）：
  - 公開入口偵測：`AWS::` 虛擬參數以外留下的 `${名稱}`（資源的 `Ref`、`Fn::GetAtt`）回報無法確認。
  - 部署映像的四個步驟的 `if` 逐字等於有映像的條件。
  - `go test` 看守：workflow、job、步驟的 `env` 不能設定 `GOFLAGS`，步驟也不能寫入它。
  - 略過發版的報告：正式參數檔有變更時回報 1 個 commit 的行為測試。
  - 文件：交接預覽的行內指令寫出 profile 與區域。
- 第十次 AI 審查的補強（見決策「PR #78 第十次 AI 審查的修正」）：
  - 文件：所有可以更新的穩定狀態都可以重試；回復指令寫出 profile 與區域。
  - 公開入口偵測：`RouteKey` 等於 `$default` 也算公開入口。
  - 三份後端 README 的發版流程與 `infra/README.md` 的平台部署說明限定正式參數檔；長期關閉 AI 的步驟補上同一個 PR 要更新的一致性檢查。

**失敗模式**

- 三個映像輸入只填一部分、沒有映像卻有 stack 接收映像、有映像卻沒有 stack 接收映像、模板不在 `infra/` 根目錄或 `infra/platform/`：build job 在建置前失敗，不推送、不部署。
- 略過時讀不到 `origin/main` 的版號：只輸出 warning，略過照常成功。
- Platform CD 要部署時版號不等於 `main` 宣告的版號：build 與 deploy 照舊失敗，不更新 stack。
- `prod-api-gateway` 更新失敗：deploy 失敗，release 不執行，不建立 tag。

**驗收**

- 本機：
  - `cd infra/contract && gofmt -l . && go vet ./... && go test -race -count=1 ./...` 通過；`cd apps/backend-go && go test -race -count=1 ./...` 通過。
  - `actionlint` 沒有新錯誤（main 上既有的 `deploy-pages.yml` SC2336 除外）；`cfn-lint infra/*.yaml infra/platform/*.yaml` 通過。
  - 每個任務修改 workflow 前，新的看守測試會失敗；修改後通過。
  - 把 `backend-v2.0.2` 的 `infra/api-gateway.yaml` 與新的 `infra/platform/api-gateway.yaml` 各自解析成資料結構（忽略註解）後相同。
  - `infra/contract/workflows` 的行為測試以 PATH 找到的 bash 加上 `--noprofile --norc -eo pipefail`（GitHub 對 `shell: bash` 的做法）實際執行 warning 步驟與略過說明步驟的腳本：`main` 宣告的版號沒有 tag 時輸出 warning、有 tag 時沒有輸出、版號檔讀不到時輸出另一種 warning，三種情況都以 0 結束，pyproject 與純文字兩種版號檔都涵蓋；略過說明對每個路徑輸出一行 notice，commit 數正確。把腳本的 warning 分支拿掉，或把 commit 數的計算改壞時，測試失敗。（任務 1.2 實作時先以 scratchpad 的臨時 git repo 手動模擬過，結果記在 tasks.md 的變更紀錄；之後改由這個測試永久檢查。）
  - 在 scratchpad 的副本把 photo-resources 的 `PythonFunctionArn` export 改名時，`platform` 的對照測試失敗。
- PR 上：Backend CI、Backend Go CI、Infra CI 與新的 Platform CI 都被觸發並通過。
- 合併後的 main：
  - Platform CD 成功，deploy job 的 log 顯示 `prod-api-gateway` 沒有變更，`platform-v1.0.0` 的 tag 與 Release 建立在合併的 commit 上。
  - Backend CD 略過，notice 是三個路徑，沒有「main 的版號沒有 tag」的 warning；Backend Go CD 略過，同樣沒有 warning。

**範圍**

- 範圍內：上面列出的 workflow（含共用部署 workflow 改名）、一致性檢查（含根套件的共用輔助函式）、模板搬移與版號檔、Go 測試的模板路徑、`infra/ai-parser.yaml` 與模板檔頭的註解、文件、兩份 delta spec。
- 範圍外：見 Non-Goals；API Gateway 模板除了檔頭與路徑相關的註解，不改任何內容。

## Risks / Trade-offs

- [第一次由 Platform CD 部署 `prod-api-gateway` 就套用了非預期的變更] → 合併前比對 `backend-v2.0.2` 的模板與新模板解析後相同、參數檔自該 tag 以來沒有變更；`aws cloudformation deploy` 對沒有變更的變更集會以 `--no-fail-on-empty-changeset` 正常結束。
- [合併時有舊的 Backend CD run 正在等待，它以舊的 workflow 定義同時部署 API Gateway] → 合併前確認 Actions 上沒有執行中或等待中的 Backend CD run；目前 `backend-v2.0.2` 已發布，沒有待部署的 Python 版本。
- [warning 誤報：main 最新 commit 的 CI 還在執行，或較新版號的部署 run 只是在等待] → 文字先請讀的人排除這兩種情況，`infra/README.md` 說明判斷方式；「合併 bump 後確認 tag」的手動檢查保留。
- [拆線後 Python 路由可能比 handler 先上線] → 同一個 PR bump 兩個版號時，兩條 CD 同時執行、不保證順序；需要程式配合的變更照「先發提供方、分成兩個 PR」，寫進 `infra/README.md` 與 `apps/backend/CLAUDE.md`。新增路由時只是短暫由舊程式回 404；改整合屬性而且需要程式配合時，順序錯的那段時間正式路由會出錯。
- [只改 Python 的 export 或只改平台的匯入] → `platform` 的對照測試由 Infra CI 在 PR 上執行，不必等到部署才被 CloudFormation 拒絕。但 main 的 branch protection 沒有任何必要檢查（2026-12-06 以 `gh api` 查 `branches/main/protection`，`contexts` 與 `checks` 都是空的；`infra/README.md` 說明這些 CI 有 paths 過濾，所以不設必要檢查），Infra CI 變紅擋不住合併，合併前要看 PR 的 checks；擋不住時的最後防線是 CloudFormation 拒絕移除仍被匯入的 export，不會改到現有資源。
- [共用輔助函式集中在根套件，改壞時三個子套件一起失敗] → 這正是去重複的目的；根套件的變動會觸發四個 CI，失敗會在 PR 上出現。
- [Backend Go CD 的略過說明顯示 `apps/backend-go` 有變更，但變更只是測試檔與 README] → 合併後的驗收紀錄寫明原因；這是既有的規則（路徑層級的說明），不改。
- [平台的第一份 Release Notes 涵蓋範圍]：`git log` 沒有跟著搬移前的路徑，`infra/platform` 只有這次的 commit，兩個參數檔有過去的 2 個 commit；內容少但正確，不另外處理。
- [共用部署 workflow 改名後，舊名稱留在 `.archify/` 的圖與 archive 的紀錄裡] → 圖等第二批完成後一次重畫（既有 Non-Goal），archive 與 `@trace` 是歷史紀錄，不改；現行文件以 `git grep` 確認沒有舊名稱。

## Migration Plan

1. PR 通過後、合併前：確認 Actions 上沒有執行中或等待中的 Backend CD run。
2. 合併前由使用者以有權限的正式 profile（例如暫時啟用的 `naver-prod-deployer`）預覽第一次交接的變更集（只建立、不執行），每個指令都明確指定同一個 profile 與 `--region ap-northeast-1`（與 Platform CD 相同；以下指令以 `naver-prod-deployer` 為例）：先以 `aws cloudformation describe-stacks --profile naver-prod-deployer --region ap-northeast-1 --stack-name prod-api-gateway --query 'Stacks[0].StackId'` 確認回傳的 stack ARN 裡的帳號與區域是正式帳號與 `ap-northeast-1`（不是別的帳號或區域裡同名的 stack）；再執行 `aws cloudformation deploy --profile naver-prod-deployer --region ap-northeast-1 --stack-name prod-api-gateway --template-file infra/platform/api-gateway.yaml --parameter-overrides file://infra/params/prod-api-gateway.json --capabilities CAPABILITY_NAMED_IAM --no-execute-changeset`，輸出必須是沒有變更（`No changes to deploy`）；若建立了非空的變更集，不要合併，先以 `aws cloudformation describe-change-set --profile naver-prod-deployer --region ap-northeast-1 --change-set-name <變更集 ARN>` 列出差異並刪除這個變更集（`aws cloudformation delete-change-set --profile naver-prod-deployer --region ap-northeast-1 --change-set-name <變更集 ARN>`），確認差異的來源再決定。比對 Git 裡的模板與參數檔不能證明線上 stack 目前用的是同一份，Platform CD 的 `--no-fail-on-empty-changeset` 也不會拒絕非空的變更集，所以第一次交接的零變更要在合併前確認（PR #78 第七次 AI 審查提出）。
3. （可選，由使用者以第 2 步的同一個正式 profile 與區域執行）合併前對 `prod-api-gateway` 做一次漂移偵測，當作交接的基準。漂移偵測是非同步的：先執行 `aws cloudformation detect-stack-drift --profile naver-prod-deployer --region ap-northeast-1 --stack-name prod-api-gateway`，記下回傳的 `StackDriftDetectionId`，再以 `aws cloudformation describe-stack-drift-detection-status --profile naver-prod-deployer --region ap-northeast-1 --stack-drift-detection-id <StackDriftDetectionId>` 輪詢，等到 `DetectionStatus` 是 `DETECTION_COMPLETE` 後才以 `aws cloudformation describe-stack-resource-drifts --profile naver-prod-deployer --region ap-northeast-1 --stack-name prod-api-gateway` 查看資源差異；是 `DETECTION_FAILED` 時記下 `DetectionStatusReason`，不把這次結果當成完整的基準。空的變更集只證明模板沒變，不證明 stack 之外沒有人改過。
4. 合併：Platform CI 通過後 Platform CD 第一次執行，部署 `prod-api-gateway`（預期沒有變更）並建立 `platform-v1.0.0`；Backend CD、Backend Go CD 略過。
5. 回復方式：
   - Platform CD 的部署失敗：CloudFormation 會自動回滾，但失敗不保證 stack 已經回到原狀，重試或提交修正之前先以第 2 步核對過的同一個正式 profile 與區域確認 stack 狀態（`aws cloudformation describe-stacks --profile naver-prod-deployer --region ap-northeast-1 --stack-name prod-api-gateway --query 'Stacks[0].StackStatus'`；下面的 `describe-stack-events` 與 `continue-update-rollback` 也都加上同樣的 `--profile` 與 `--region`）：失敗發生在更新開始之前（例如取得憑證或建立變更集時）stack 會維持原本的穩定狀態（建立或匯入後沒更新過的 stack 是 `CREATE_COMPLETE` 或 `IMPORT_COMPLETE`，更新過的是 `UPDATE_COMPLETE`），更新開始後失敗則會回滾到 `UPDATE_ROLLBACK_COMPLETE`；`CREATE_COMPLETE`、`UPDATE_COMPLETE`、`UPDATE_ROLLBACK_COMPLETE`、`IMPORT_COMPLETE`、`IMPORT_ROLLBACK_COMPLETE` 都可以再更新（`ROLLBACK_COMPLETE` 是建立失敗，不能更新）；`UPDATE_ROLLBACK_IN_PROGRESS` 要等回滾結束；`UPDATE_ROLLBACK_FAILED` 要先以 `aws cloudformation describe-stack-events --profile naver-prod-deployer --region ap-northeast-1 --stack-name prod-api-gateway` 找出回滾失敗的原因、排除後執行 `aws cloudformation continue-update-rollback --profile naver-prod-deployer --region ap-northeast-1 --stack-name prod-api-gateway --role-arn arn:aws:iam::<帳號 ID>:role/naver-cfn-exec-prod`，回到 `UPDATE_ROLLBACK_COMPLETE` 並確認正式 API 可用之後，才依失敗原因重跑或提交修正。暫時性的失敗在原本的 run 選「Re-run failed jobs」（重跑使用原本的 commit 與 workflow 檔）。需要新 commit 的修正：修正若動到 Platform CI 的觸發路徑（例如模板或正式參數檔），合併後就會重新觸發，版號仍是 `1.0.0`、tag 不存在就會再部署；若只動到觸發路徑以外的檔案（例如 `.github/workflows/platform-cd.yml`、`.github/workflows/deploy-component.yml`），合併不會觸發 Platform CI，要在同一個 PR bump `infra/platform/VERSION`（例如改成 `1.0.1`），合併後由新的 Platform CI 觸發 Platform CD 部署修正後的 commit。
   - 要退回由 Backend CD 部署 API Gateway：revert 這個 PR，並由使用者一併刪除 `platform-v1.0.0` 的 tag 與 Release（否則日後重新合併時 Platform CD 會因 tag 已存在而略過，第一次接手部署的驗收不會發生，tag 也指向被 revert 的 commit）；不刪的話，重新合併時把版號改成 `1.0.1`。revert 後模板回到 `infra/api-gateway.yaml`，內容、stack 名稱與參數檔都沒有變。
   - revert 只在還沒有後續平台發版時適用：之後再 revert，API Gateway 會交回 Backend CD，但 Python 的版號已經發布，Backend CD 只會略過，不會部署。那時改以平台線往前修正，或依 `infra/README.md` 的平台緊急回復處理。

## 後續事項

這次不做，記下觸發條件，留給之後的 change：

- 同版號發版的競爭（PR #78 第七次 AI 審查提出，使用者決定另開 change）：commit A 調升版號、commit B 在 A 的 tag 建立之前修正模板或正式參數檔而沿用同一版號時，A 與 B 的版號都等於 `main` 宣告的版號；若 A 先部署並建立 tag，B 的 CD 會因 tag 已存在而略過，正式環境留下 A 的內容。這是共用部署 workflow 既有的行為，Python、Go 與平台三條線都有。要處理時在 `deploy-component.yml` 部署前，除了比對版號，再比對候選 commit 與 `origin/main` 的部署內容（模板、正式參數檔，有映像的線還有映像的來源），內容已落後就不部署也不建立 tag，並在 `delivery-pipelines` spec 加入 A、B 同版號但內容不同的情境。

- 照片 bucket 拆出時：`platform` 會需要 S3 的刪除政策分類。分類表已在這個 change 搬到根套件（任務 2.4），屆時只改根套件那一份。
- 照片 bucket 拆出時：`photo-storage` 進平台線之後，stack 層級仍是單向（`photo-storage` 在最底層，兩個函式 stack 匯入它，API Gateway 再匯入函式），但發版線層級的平台會同時在兩條函式線的上游與下游。這次「三條線互不等待」成立，是因為平台只在下游；屆時 Platform CD 的一個 run 會依序更新兩個 stack，中間可能隔著別條線的部署，bucket export 的搬移也會同時動到三個子套件各自寫的名稱，要在那個 change 重新設計部署順序。
- CI/CD 對齊第二批：跨線的看守規則（concurrency group 互不相同、區域相同、tag 前綴互不為開頭、每個正式 stack 只屬於一條線）改成對一張發版線表逐對檢查，加入 Web 時不必再寫一份；共用部署 workflow 的測試從 `backend_cd_test.go` 搬出（workflow 已在這個 change 改名為 `deploy-component.yml`，測試檔還沒搬）。
- Platform CD 的部署關卡不含 Go 端 `apps/backend-go/infra_contract_test.go` 對 API Gateway 模板（AI 路由與呼叫權限路徑）的檢查：它只在 Backend Go CI 執行，main 上 Backend Go CI 失敗不會擋下平台部署。PR 階段兩邊都會執行，拆線前 Backend CD 也沒有等它，所以不是回歸（PR #78 的 AI 審查提出，第二次審查再次提出，使用者決定維持後續事項）；之後若要擋，再評估把這項檢查搬進 `infra/contract/platform` 或讓 Platform CD 等 Backend Go CI。
- 反方向也有同樣的缺口（PR #78 第四次 AI 審查提出）：只改提供方（photo-resources 或 ai-parser）的 export 時，`platform` 的名稱衝突與匯入對照（`TestAPIGatewayImportsMatchExportedNames`）只在 Infra CI 執行，Backend CD 與 Backend Go CD 不等它，可能送出注定被 CloudFormation 拒絕的正式更新（失敗會回滾，不改到現有資源）。和上一項一起評估：讓提供方的 CI 也執行這項對照，或改成發版線之間的共同關卡。
- CI 看守補強清單（依決策「PR #78 的合併門檻」移出本 PR，之後另開 change 一起處理；之後 AI 審查提出的同類項目也加在這裡）：
  - 必要步驟的看守（`unconditionalCheckProblems`）在訊息裡印出的步驟名稱也經過數字遮蔽（第十次 AI 審查第 3 項）。
  - 映像輸入的行為測試補兩個反例：三個映像輸入都填但沒有 stack 接收映像、三個都不填卻有 stack 接收映像（第十次第 5 項；`deploy-component.yml` 這兩個拒絕分支目前只有靜態檢查）。
  - CI 必要檢查 job 的 checkout 只測觸發的 commit：不能指定 `repository`，`ref` 只能不寫或寫成事件本身的 commit；不小心寫成 `ref: main` 時 CI 測到的可能是另一個 commit（第十次第 6 項）。
  - 必要步驟生效的 `shell`（第十次第 4 項，目前記為已知限制）：要刻意寫成 `bash -n {0}` 這類設定才會發生；若要處理，比照工作目錄依步驟、job、workflow 的順序檢查生效的 shell。
- 公開入口的 spec 文字：主 spec `infrastructure-environments` 的公開入口情境只寫「沒有以 `ANY ` 開頭的路由」，任務 2.14 讓實作另外擋下 `$default` 路由（比 spec 嚴格，不違反 spec）；下次修改這個 spec 時把 `$default` 寫進去。
- CI 看守補強清單（續，第十一次 AI 審查）：
  - Platform CD 的觸發來源只靠 workflow 名稱：掃描 `.github/workflows` 全部 workflow，確認只有 `platform-ci.yml` 叫 `Platform CI`（第十一次 D）。
  - 平台拒絕映像輸入的看守訊息只回報多出的輸入名稱，不印出值（第十一次 E）。
  - 讀版號的已知限制（第十一次 F）：若要處理，在不持有部署憑證的 build 或 Backend CI 比對 `tomllib` 解析的 `project.version` 與 sed 讀到的值，不一致就失敗。
- 維運文件補強（第十二次 AI 審查第 3 項）：Python、Go、平台的緊急回復與其他以 `rm -rf "$WORK_DIR"` 結尾的指令區塊，改成在 `set -euo pipefail` 的 Bash 子 shell 裡執行並以 `trap` 清理暫存目錄，取檔或部署失敗時保留失敗的結束狀態。
- 封存前整理的後續項目（PR #78 審查循環結束後的 AI 審查與 `/spectra-verify` 提出，討論串已回覆並 resolve）：
  - 恢復正式節流的維運文件：先以 `aws cloudformation get-template` 讀取 `prod-api-gateway` 目前部署的模板，再依它與正式參數恢復，不以工作目錄的模板為準（這段文字在本 change 之前就存在）。
  - 只重跑 release 的維運文件：部署成功、release 失敗後若已有後續部署，重跑前先核對 stack 目前的部署內容與 tag、Release 是否已建立，已有後續部署時依歷史發版處理。
  - 交接或預覽正式變更集的文件：從已通過 CI 的提交建立乾淨的 worktree 執行並記錄提交 SHA（這次交接實際上是在工作目錄乾淨、HEAD 等於 PR 最新提交 `907fbbb` 時執行）。
  - `platform` 的匯出名稱對照改成分別以 `test`、`prod` 參數求出有效的匯入與匯出再逐環境比對，只限測試環境的匯入不擋平台發版（目前的誤判方向是讓 CI 失敗，不會放行錯誤的模板）。
  - Backend CD 的看守：略過發版的條件只准兩個通知步驟使用，其他非映像步驟一律不寫 `if`，補 `Validate inputs` 誤設條件的反例。
  - 失敗訊息的遮蔽：Backend Go CD 跨線的區域比對只列出發版線名稱、不印原值；Platform CI 的 cfn-lint 版本檢查只回報步驟位置，不印完整的 `pip install` 參數。
  - 略過報告的行為測試補平台的路徑：tag 用 `platform-v1.0.0`、tag 之後只有一個 commit 改 `infra/params/prod-api-gateway.json`，參數檔那一行是 1 個 commit、`infra/platform` 那一行沒有變更（`/spectra-verify` 建議；目前由 `platform_cd_test.go` 確認傳入的路徑，加上 Python 路徑的行為測試間接證明）。
  - `aws-actions/configure-aws-credentials@v5` 以 Node.js 20 為目標，GitHub Actions 已改用 Node.js 24 強制執行並輸出棄用 warning（合併後的 Platform CD 觀察到）；升級到支援 Node.js 24 的版本時，三條 CD 與 Deploy Test 一起改。
