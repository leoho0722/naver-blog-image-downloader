## Context

**現況**（2026-12-09 讀取 repo 確認）：

- `infra/photo-resources.yaml` 定義 `PhotoBucket`（`DeletionPolicy: RetainExceptOnCreate`、`UpdateReplacePolicy: Retain`），以 `PhotoBucketName` 輸出匯出 `${Environment}-PhotoBucketName`。Python 函式的 `S3_BUCKET_NAME` 是 `!Ref PhotoBucket`，`PythonPolicy` 的 S3 權限用 `${PhotoBucket.Arn}`。參數 `PhotoBucketName` 預設空字串：正式參數檔給 `naver-blog-download-jobs`，測試不給、由 CloudFormation 產生名稱。bucket 的 CORS 由受保護參數 `WebOrigin` 控制（只有測試給值）。
- `infra/ai-parser.yaml` 在 IAM 的兩個陳述與 `S3_BUCKET_NAME` 共三處以 `Fn::ImportValue: ${Environment}-PhotoBucketName` 取得 bucket 名稱；兩個參數檔都只有 `Environment`。
- 平台發版線（`infra/platform/`、Platform CI／CD）目前只部署 `prod-api-gateway`。Platform CI 以 `cfn-lint infra/platform/*.yaml` 檢查平台資料夾的所有模板，並執行根套件與 `platform` 的一致性檢查。共用部署 workflow `deploy-component.yml` 依 stack 清單的順序逐一以 `aws cloudformation deploy` 更新，任何一個失敗就停止，後面的 stack 不更新，也不發版；它不檢查 stack 是否已經存在，不存在時 `deploy` 會嘗試建立。
- `infra/contract/workflows` 的 `TestDeployTestParameterFilesMatchTemplates` 要求測試 stack 模板裡每個沒有預設值的參數，都由測試參數檔、映像參數或受保護參數（`deployTestProtectedParameters`，目前是 `AnthropicSecretArn`、`WebOrigin`）提供。`TestPlatformChangesDoNotReachPythonReleaseLine` 確認平台檔案（`platformFileSamples`）不會觸發 Backend CI；`backendGoCIExcludedSamples` 列出不能觸發 Backend Go CI 的檔案。
- `infra/contract` 根套件的刪除政策分類表已經有 `AWS::S3::Bucket`（屬於「持有資料」），#60 列的「在根套件的分類表加上 S3」已在 #78 完成，這次只要讓 photo-storage 模板也接受同一張表的檢查。
- 帳戶基礎 stack 的部署角色以 `stack/prod-*`、`stack/test-*` 限定 stack，正式執行角色的 S3 權限以 bucket 名稱 `naver-blog-download-jobs` 限定（已含 `s3:PutLifecycleConfiguration`、`s3:PutBucketVersioning`，#73 也不必改），測試執行角色以 `test-*` 限定，所以新的 `prod-photo-storage`、`test-photo-storage` 不需要修改帳戶基礎 stack（`infra/account-bootstrap.yaml` 目前 50,938 位元組，2026-12-09 以 `wc -c` 量測，上限 51,200 位元組，幾乎沒有空間再加內容）。
- 本機身分：`naver-test-deployer` 的政策 `NaverTestDeployerPolicy`（不在 repo）只能操作 `test-photo-resources`、`test-ai-parser`、`test-api-gateway` 三個 stack，`infra/README.md` 記載它沒有 Lambda 列表、日誌讀取等讀取權限；`naver-prod-deployer` 平時停用，能操作 `prod-*`、執行匯入與讀取檢查，每次啟用前要取得使用者同意。
- Deploy Test 只能從 `main` 觸發，而且一律用 `main` 上的模板（`infrastructure-environments` 的「Test environment deploys on demand」），所以分支上的模板只能以本機部署在測試環境演練。`aws cloudformation deploy` 對沒有傳入的參數一律沿用 stack 上的前值（`infra/README.md` 的受保護值一節，已實測）。

**限制**（AWS 文件，2026-12-09 以 Context7 查證）：

- export 被其他 stack 匯入時，不能刪除或修改；export 名稱在同一個區域必須唯一。
- `DeletionPolicy` 也適用於「從模板移除資源後更新 stack」；`RetainExceptOnCreate` 除了建立它的那次操作回滾之外，行為等同 `Retain`，所以 bucket 從 `prod-photo-resources` 移除時會留在 AWS 上。
- 匯入（`IMPORT` 變更集）不能同時建立、刪除資源或修改屬性；要匯入的資源必須有 `DeletionPolicy`；同一個資源不能匯入兩個 stack。匯入後建議先做漂移偵測再進行其他操作；漂移偵測只比對模板有寫出的屬性。
- stack refactoring 期間不能新增參數、條件或 mappings。

**架構審查**：本 design 的第一版經 2026-12-09 的架構審查後修訂，使用者採用三項調整：photo-storage 模板與 bucket 屬性檢查提前到 PR 2、兩個後端 CI 不監聽 photo-storage 模板、其餘修正照審查建議（見 proposal 的 Alternatives Considered）。

## Goals / Non-Goals

**Goals:**

- 正式與測試的照片 bucket 改由 `prod-photo-storage`、`test-photo-storage` 管理，bucket 名稱、物件、設定、CORS 與 IAM 權限都不變，過程中服務不中斷。
- `infra/platform/photo-storage.yaml` 是唯一定義 bucket 的模板，只放 S3 資源，匯出 `${Environment}-PhotoBucketName`；`photo-resources` 與 `ai-parser` 都以 `Fn::ImportValue` 取得 bucket 名稱，參數檔不再含 bucket 名稱。
- bucket 不歸任何 stack 管理的期間只有「PR 2 的 Backend CD 完成」到「正式匯入完成」，不受其他 PR 的審查影響。
- Platform CD 依序部署 `prod-photo-storage` 與 `prod-api-gateway`；Platform CI、Deploy Test、`infra/contract` 與 `infra/README.md` 對應更新；三條發版線維持互不觸發。
- 每一步在合併前先於測試環境演練；回復程序在遷移期間與完成後都正確。

**Non-Goals:**

- 不改 bucket 的任何設定：正式 `packages/` 的到期規則、舊版本清理與版本控制改為 Suspended 是 #73，在這個 change 完成之後另外處理。
- 不搬 IAM 權限：兩個函式的 S3 權限照舊留在各自的 stack；不拆成兩個 bucket。
- 不修改帳戶基礎 stack 與部署角色、執行角色。
- 不把 Platform CD 的略過說明與 Release Notes 路徑按模板拆開：記到 #81，在 #73 之前處理（見 Risks）。
- 不處理 #81 的其他 CI 看守與維運文件項目、#63 的共用發版流程，也不重畫 `.archify/` 的架構圖（沿用 change `04-add-platform-release-line` 的 Non-Goals：等 CI/CD 對齊第二批完成後一次重畫）。
- 不改 Python、Go 的程式碼；三條線的版號 bump 只是為了讓 CD 部署模板。

## Decisions

### 三個 PR 依「先放手、再匯入」的順序發布

依使用者 2026-12-09 的選擇分三個 PR，並依架構審查調整各 PR 的內容。每一步成功後才進行下一步：

| 步驟 | 內容 | 版號 | 部署 | 前提 |
| --- | --- | --- | --- | --- |
| PR 1 | Go 改用參數 `PhotoBucketName` 取得 bucket 名稱 | Go `1.0.1` → `1.0.2` | Backend Go CD 更新 `prod-ai-parser` | 測試演練完成 |
| PR 2 | Python 的 stack 移除 `PhotoBucket` 與它的 export，改用參數 `PhotoBucketName`；新增 photo-storage 模板、參數檔與 bucket 屬性檢查 | Python `2.0.2` → `2.0.3`，平台不變 | Backend CD 更新 `prod-photo-resources`；Platform CD 略過 | PR 1 已部署、`prod-PhotoBucketName` 沒有匯入方、測試演練完成 |
| 正式匯入 | 以 `main` 上的 photo-storage 模板在本機匯入 `prod-photo-storage` 並補上 export | 無 | 本機（`naver-prod-deployer`） | PR 2 已部署 |
| PR 3 | Platform CD 與 Deploy Test 接上 photo-storage；兩個後端改回 `Fn::ImportValue`，移除過渡參數 | 平台 `1.1.0` → `1.1.1`、Go `1.0.2` → `1.0.3`、Python `2.0.3` → `2.0.4` | Platform CD、Backend Go CD、Backend CD | 正式匯入完成、測試演練完成 |

- 理由：export 被匯入時不能移除，所以 Go 要先停止匯入（PR 1），Python 才能移除 export（PR 2）；一個資源只能屬於一個 stack，所以 Python 放手之後才能匯入新的 stack。
- photo-storage 模板與屬性檢查放在 PR 2：匯入用的是 `main` 上審查過的模板，Backend CD 完成後就能立刻匯入，bucket 不歸任何 stack 管理的期間不受 PR 3 的審查輪數影響（PR #78 最後有 16 個 commit、94 則審查，2026-12-09 以 `gh pr view` 查詢）；屬性檢查在同一個 commit 原樣搬移，等價性由 diff 證明，不必刪除後在下一個 PR 重寫。PR 2 不 bump 平台版號，Platform CD 依既有規則略過並留下 notice，這是預期結果。
- PR 3 合併時 export 已經存在，三條 CD 先後不定也不會出錯，符合 `infra/README.md`「三條發版線的部署順序」中可以同一個 PR bump 多條線的條件。
- 版號都是 patch：不改程式、只改基礎設施的部署方式（#60 定案）。
- 替代方案：照 #60 原文分成四個 PR，使用者選擇三個 PR。CloudFormation 的 stack refactoring 不採用：refactor 期間不能新增參數、條件或 mappings，而 photo-storage 需要 `PhotoBucketName`、`WebOrigin` 與 bucket 的條件；匯入的做法已在 change `01-manage-all-environments-with-cloudformation` 實際用過。

### 過渡期以參數傳遞 bucket 名稱

PR 1 到 PR 3 之間，兩個後端模板都以參數 `PhotoBucketName` 取得 bucket 名稱：

- `infra/ai-parser.yaml`（PR 1）新增參數 `PhotoBucketName`：型別 String、沒有預設值、`AllowedPattern` 只接受 3 到 63 個字元的 bucket 名稱（不接受空字串），原本三處 `Fn::ImportValue` 改用這個參數。
- `infra/photo-resources.yaml`（PR 2）的既有參數 `PhotoBucketName` 拿掉預設值並改成不接受空字串，函式的 `S3_BUCKET_NAME` 與 `PythonPolicy` 的 S3 資源改用 `arn:${AWS::Partition}:s3:::${PhotoBucketName}`（值與原本的 `${PhotoBucket.Arn}` 相同）。
- 正式值寫進參數檔：`infra/params/prod-ai-parser.json` 新增 `PhotoBucketName: naver-blog-download-jobs`（`prod-photo-resources.json` 本來就有）。測試的 bucket 名稱由 CloudFormation 產生，依 `infra/README.md`「不放進 GitHub 的值」的規則不寫進參數檔：演練時本機部署給定一次，之後 Deploy Test 省略這個參數，`aws cloudformation deploy` 沿用 stack 上的值。
- 因此 PR 1 把 `PhotoBucketName` 加進 `infra/contract/workflows` 的 `deployTestProtectedParameters`（測試參數檔與 Deploy Test 都不能出現它），PR 3 兩個模板都移除這個參數時原本計畫一併從清單移除；實作時因 Deploy Test 改為更新 `test-photo-storage`，它的測試 bucket 名稱仍是受保護值，依 PR #88 的審查保留在清單中。
- 不接受空字串的理由：測試 stack 原本的值是空字串，萬一沒有先在本機給定就被 Deploy Test 部署，參數檢查會直接失敗，而不是部署出 `S3_BUCKET_NAME` 為空的函式。
- PR 3 把這兩個參數連同 `prod-ai-parser.json`、`prod-photo-resources.json` 裡的 `PhotoBucketName` 一起移除。

### photo-storage 模板逐字沿用 bucket 定義

`infra/platform/photo-storage.yaml`（PR 2）只放 S3 資源，目前只有 `PhotoBucket` 一個，屬性從 `infra/photo-resources.yaml` 逐字搬過來（加密、禁止 SSE-C、CORS、生命週期、`TransitionDefaultMinimumObjectSize`、擁有權、公開存取封鎖、版本控制），邏輯名稱同樣是 `PhotoBucket`，刪除政策 `RetainExceptOnCreate`／`Retain`。spec 以「只放 S3 資源、不放函式與 IAM」限制它，日後加 bucket policy 不必改 spec：

- 參數：`Environment`（只接受 `test`、`prod`）、`PhotoBucketName`（預設空字串，空字串時由 CloudFormation 產生名稱）、`WebOrigin`（`NoEcho`、預設空字串，只有測試給值）。`AllowedPattern` 與說明沿用 photo-resources 的寫法。
- `Mappings` 的 `BucketVersioning`、條件 `ExpireTemporaryPackages`、`CleanUpIncompleteUploads`、`HasWebOrigin`、`HasPhotoBucketName` 一起搬過來。`CleanUpIncompleteUploads` 在 photo-resources 也還有 IAM 權限在用，兩邊各留一份。
- 輸出 `PhotoBucketName` 匯出 `${Environment}-PhotoBucketName`，名稱與現在相同。
- 參數檔：`infra/params/prod-photo-storage.json`（`Environment: prod`、`PhotoBucketName: naver-blog-download-jobs`）、`infra/params/test-photo-storage.json`（只有 `Environment: test`）。測試的 bucket 名稱與 `WebOrigin` 是只存在 stack 的值，匯入時在本機給定。
- photo-resources 移除 bucket 後，`WebOrigin`、`HasWebOrigin`、`ExpireTemporaryPackages`、`HasPhotoBucketName` 與 `EnvironmentSettings` 的 `BucketVersioning` 在 photo-resources 已經沒有使用者，一併移除（cfn-lint 會對未使用的參數與條件發出警告）。
- 屬性檢查：`infra/contract/shared` 對 bucket 屬性的斷言在同一個 commit 搬到 `infra/contract/platform`，斷言內容不變，只換載入的模板與參數檔。

### 本機匯入 photo-storage 並補上 export

`test-photo-storage`（PR 2 的演練）與 `prod-photo-storage`（PR 2 部署後）都照 `infra/README.md`「重新匯入正式資源」的做法建立：

1. 在 repo 外複製一份 photo-storage 模板（測試演練用分支上的版本，正式用 `main` 上的版本），只做兩項機械式修改：刪除 `Outputs`（匯入那一次不能新增輸出）、`PhotoBucket` 的 `DeletionPolicy` 改成 `Retain`（匯入失敗時最安全）。
2. 在 repo 外準備 resources-to-import 檔：`ResourceType: AWS::S3::Bucket`、`LogicalResourceId: PhotoBucket`、`ResourceIdentifier.BucketName` 是實際的 bucket 名稱。
3. 以 `--change-set-type IMPORT`、`--role-arn` 指定該環境的執行角色建立變更集；參數：正式用 `prod-photo-storage.json`，測試另外給定實際的 bucket 名稱與 `WebOrigin`（`http://localhost:4173`）。檢視變更集只有一項「匯入 `PhotoBucket`」，再執行。
4. 漂移偵測：`PhotoBucket` 必須是 `IN_SYNC`；有差異就修正模板（正式環境的修正要另開 PR 合併到 `main`，平台版號不變），直到沒有差異。
5. 以同一份模板（未修改的版本）與參數檔、同樣的執行角色執行 `aws cloudformation deploy`：變更集只應該有「加入輸出與 export」與「刪除政策改回 `RetainExceptOnCreate`」，不應該有替換或屬性修改。再執行一次應回報沒有變更。
6. 正式環境開啟 termination protection。

### 平台線依序部署 photo-storage 與 API Gateway

PR 3 讓平台線接手部署：

- Platform CD 的 stack 清單改為兩行，順序是 `prod-photo-storage`（`infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`）再 `prod-api-gateway`；photo-storage 更新失敗時不更新 API Gateway，也不發版。略過說明與 Release Notes 的路徑加上 `infra/params/prod-photo-storage.json`。
- Platform CI 的觸發路徑在 PR 2 就加上 `prod-photo-storage.json` 與 `test-photo-storage.json`（`infra/platform/**` 已涵蓋模板），讓參數檔的變更從一開始就經過檢查。
- Deploy Test 在更新 `test-photo-resources` 之前先更新 `test-photo-storage`（只傳 `test-photo-storage.json`，其餘沿用 stack 上的值），摘要列出四個 stack 的狀態。
- 平台線因此同時在兩條函式線的上游（提供 bucket 名稱）與下游（匯入兩個函式的 ARN）；stack 之間的依賴仍是單向（photo-storage → 兩個函式 stack → api-gateway）。`infra/README.md`「三條發版線的部署順序」補上：新增 photo-storage 的 export 而函式線要開始匯入時，先發平台線；移除時反過來；一次合併同時需要兩個方向時，拆成「平台 → 函式線 → 平台」三個 PR；export 的**值**要改（換 bucket、拆 bucket）不在這個規則內，要重走這次的過渡參數流程。
- 替代方案：photo-storage 自成一條發版線。不採用：每條線要多一組 workflow 與看守測試；等 #63 讓新增發版線變便宜、bucket 設定變更變頻繁，或拆服務後出現更多儲存資源時再評估。

### 介面檢查放在兩邊的測試，後端 CI 不監聽 photo-storage 模板

依使用者 2026-12-09 的決定（架構審查建議），跨模板的介面檢查放在提供方與匯入方各自的測試，Backend CI 與 Backend Go CI 的觸發路徑都不加入 photo-storage 的模板與參數檔：

- 匯入方（PR 3）：`infra/contract/aiparser` 與 `infra/contract/shared` 確認匯入的 `${Environment}-PhotoBucketName` 由 `infra/platform/photo-storage.yaml` 匯出。只改匯入方模板時，匯入方自己的 CI 本來就會執行。
- 提供方（PR 3）：`infra/contract/platform` 確認 photo-storage 匯出的名稱就是 photo-resources 與 AI 解析器模板匯入的名稱，由 Platform CI 執行。只改提供方時，Platform CI 擋下；Infra CI 在任何 `infra/**` 變更時執行整個 `infra/contract`；部署時 CloudFormation 也不允許修改被匯入的 export。
- 不讓後端 CI 監聽的理由：多監聽對部署把關沒有幫助，卻會打破 `TestPlatformChangesDoNotReachPythonReleaseLine` 守住的「平台檔案不觸發 Python 發版線」，讓只改 bucket 的 PR 多跑兩條後端 CI；若當時後端版號恰好還沒有 tag，甚至會觸發後端的正式部署。
- 看守（PR 2）：photo-storage 的模板與兩個參數檔加入 `platformFileSamples`（不能觸發 Backend CI），模板與正式參數檔加入 `backendGoCIExcludedSamples`（不能觸發 Backend Go CI）；Infra CI 的已知模板清單加入 photo-storage 模板。

### 測試環境先演練，每一步都在合併前完成

每個 PR 合併前，先以 `naver-test-deployer` 在本機用分支上的模板更新對應的測試 stack，並以測試 API 實際送出一次一般任務與 AI 任務、打包並下載 ZIP，確認兩個函式仍然讀寫同一個 bucket：

- PR 1：以分支的 `ai-parser.yaml` 更新 `test-ai-parser`，給定 `PhotoBucketName`（測試 bucket 的實際名稱，從 `test-photo-resources` 的 `PhotoBucket` 實體 ID 取得，不寫進 repo 或 PR）；映像參數省略，沿用 stack 上的值。
- PR 2：先確認 `test-PhotoBucketName` 已沒有匯入方（`aws cloudformation list-imports`），再以分支的 `photo-resources.yaml` 更新 `test-photo-resources` 並給定 `PhotoBucketName`；接著依「本機匯入 photo-storage 並補上 export」以分支的 photo-storage 模板匯入 `test-photo-storage`。
- PR 3：以分支的模板更新 `test-photo-storage`（應回報沒有變更）、`test-photo-resources` 與 `test-ai-parser`（改回 `Fn::ImportValue`）。

從演練開始到那個 PR 合併之前，測試 stack 領先 `main`。這段期間以 `gh workflow disable deploy-test.yml` 暫停 Deploy Test，合併後以 `gh workflow enable deploy-test.yml` 恢復，比口頭約定可靠。萬一在暫停前被執行，以 `main` 的舊模板部署的結果（推論，未實測）：

- PR 1 演練之後：舊的 AI 解析器模板改回匯入 `test-PhotoBucketName`，export 仍在，部署成功，只是要重新演練。
- PR 2 演練之後：`test-photo-resources` 的 `PhotoBucketName` 已是實際名稱，`deploy` 沿用這個前值，舊模板仍定義 bucket，CloudFormation 嘗試建立同名的 bucket 而失敗並回滾，stack 不變。
- PR 3 演練之後：`test-photo-resources` 已經沒有 `PhotoBucketName` 參數可以沿用，舊模板缺少這個必填參數，建立變更集就失敗，stack 不變。

### PR 2 部署後只能往前修正

從 PR 2 部署到正式環境開始：

- **不能 revert PR 2**：revert 後的模板又定義 `PhotoBucket`，CloudFormation 會嘗試建立已存在的 `naver-blog-download-jobs`，更新失敗並回滾（推論，未實測）。有問題時以新的 PR 往前修正。
- **緊急回復的下限**：取舊 tag 模板的緊急程序，Python 不能早於 `backend-v2.0.3`，Go 不能早於 `backend-go-v1.0.2`（`backend-go-v1.0.1` 匯入的 export 在 PR 2 部署到正式匯入之間不存在；正式匯入完成後 export 恢復存在，`backend-go-v1.0.1` 的模板除了註解與 `backend-go-v1.0.3` 相同，所以 PR 3 部署後 Go 不再有下限，`infra/README.md` 的「回復的下限」以此為準）；photo-storage 沒有比 `platform-v1.1.1` 更早的版本，API Gateway 不受影響。需要退回舊程式時，用目前的模板搭配舊映像的 digest。
- `infra/README.md` 受影響的章節：標準回復、緊急回復（Python、Go、平台）、災難復原表、重新匯入正式資源的順序與範例、首次建立 `prod-ai-parser` 的前提、本機部署測試環境的首次建立指令（`WebOrigin` 改傳給 photo-storage；傳給已沒有這個參數的模板會被忽略，bucket 就沒有 CORS）、刪除測試 stack 時取得 bucket 名稱的指令。PR 1 加入「遷移進行中」的說明，PR 2 在其中寫上回復下限，PR 3 改寫上述各章節並移除「遷移進行中」。

### 本機身分與使用者同意點

- 測試環境的所有操作與讀取檢查都用 `naver-test-deployer`。帳戶擁有者擴充 `NaverTestDeployerPolicy` 時，一次涵蓋演練會用到的動作：`test-photo-storage` 的建立、匯入與更新，`ListImports`，漂移偵測（`DetectStackDrift`、`DescribeStackDriftDetectionStatus`、`DescribeStackResourceDrifts`），stack 事件與資源的讀取，以及測試 bucket 的 `head-bucket`（需要 `s3:ListBucket`）；擴充後逐一實際呼叫確認，避免演練卡在中途、再多用一個政策版本（上限 5 個）。
- 正式環境的檢查與匯入需要 `naver-prod-deployer`，分兩次啟用，每次啟用前取得使用者同意、用完立刻停用：
  - 第一次：PR 2 合併前的檢查、Backend CD 部署後的驗收與正式匯入，連續完成。PR 1 的正式驗收也併在這次的合併前檢查。
  - 第二次：PR 3 部署後的驗收。
- 物件不會因 stack 操作消失的證據：stack 事件裡 `PhotoBucket` 的 `DELETE_SKIPPED` 加上 `head-bucket` 成功。不用 `list-objects-v2` 的 `KeyCount` 比對，它單頁最多 1000 筆，物件多時前後都是 1000。

### 合併門檻：只修影響部署或維運的問題

沿用 change `04-add-platform-release-line` 的決策「PR #78 的合併門檻」與 `harden-prod-cors-origin-checks` 的做法：三個 PR 的 AI 審查與 `/spectra-review`，只修會讓部署出錯、讓資料或權限改變，或照文件操作會出事的問題；看守加強、覆蓋補強與訊息細節記到 #81。

### Spectra change 跨三個 PR 的提交方式

依使用者 2026-12-09 的選擇，整個搬移是一個 change：change 的檔案在 PR 1 提交，之後每個 PR 一併更新 tasks.md 的勾選；PR 3 合併、三條 CD 成功並完成正式驗收後，另開一個 PR 執行 `/spectra-archive`（比照 #82、#83：要等部署後的驗收才能封存）。spec 只描述搬移完成後的狀態，過渡期的參數寫在這份 design，不寫進 spec。

## Implementation Contract

**範圍內**：上面各決策列出的模板、參數檔、三個 workflow（Platform CI、Platform CD、Deploy Test）、`infra/contract` 的對應測試、三個版號檔、`infra/README.md`，以及測試與正式環境的 stack 操作。

**範圍外**：bucket 設定的任何變更（#73）、Backend CI 與 Backend Go CI 的觸發路徑、帳戶基礎 stack、Python 與 Go 的程式碼、Web、`.archify/`、Platform CD 略過說明按模板拆開（#81）與 #63 的項目。

**每一步完成時的可觀察結果**：

- **PR 1 部署後**：Backend Go CD 成功並建立 `backend-go-v1.0.2`。正式環境的細部驗收併在 PR 2 合併前的檢查：`prod-ai-parser` 的 Go 函式 `S3_BUCKET_NAME` 仍是 `naver-blog-download-jobs`；`aws cloudformation list-imports --export-name prod-PhotoBucketName` 回報沒有任何 stack 匯入（CLI 以錯誤訊息表示沒有匯入方）。
- **PR 2 部署後**：Backend CD 成功並建立 `backend-v2.0.3`；Platform CD 略過並留下 notice；`prod-photo-resources` 的 stack 事件有 `PhotoBucket` 的 `DELETE_SKIPPED`，資源清單沒有 `AWS::S3::Bucket`，輸出沒有 `PhotoBucketName`；`aws s3api head-bucket --bucket naver-blog-download-jobs` 成功；Python 函式的 `S3_BUCKET_NAME` 不變。
- **正式匯入後**：`prod-photo-storage` 的漂移偵測回報 `PhotoBucket` 為 `IN_SYNC`；輸出 `PhotoBucketName` 匯出 `prod-PhotoBucketName`，值是 `naver-blog-download-jobs`；以 `main` 上的模板再部署一次回報沒有變更；termination protection 已開啟。
- **PR 3 部署後**：Platform CD 對 `prod-photo-storage` 與 `prod-api-gateway` 都回報沒有變更並建立 `platform-v1.1.1`；Backend Go CD 與 Backend CD 成功並建立 `backend-go-v1.0.3`、`backend-v2.0.4`；`list-imports --export-name prod-PhotoBucketName` 列出 `prod-ai-parser` 與 `prod-photo-resources`；在 GitHub Pages 網站各以一般模式與 AI 模式查詢一篇文章並下載 ZIP 成功。

**一致性檢查（`infra/contract`，每個 PR 都要通過 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`）**：

- PR 1：`aiparser` 的測試確認三處都以參數 `PhotoBucketName` 取得 bucket 名稱、參數沒有預設值也不接受空字串、正式參數檔的值是 `naver-blog-download-jobs`、測試參數檔沒有這個參數；介面測試不再要求 AI 解析器匯入 bucket 名稱；`deployTestProtectedParameters` 含 `PhotoBucketName`，`TestDeployTestParameterFilesMatchTemplates` 通過。
- PR 2：`shared` 的測試確認 photo-resources 沒有 `AWS::S3::Bucket`、輸出只剩 `PythonFunctionArn`、`S3_BUCKET_NAME` 與 S3 權限的 ARN 都由參數 `PhotoBucketName` 組成、參數沒有預設值也不接受空字串；`platform` 的 photo-storage 測試涵蓋從 `shared` 原樣搬來的 bucket 屬性斷言、只放 S3 資源、刪除政策分類、沒有帳號識別值、輸出與 export 名稱；export 名稱衝突檢查把 photo-storage 加入提供方；`workflows` 的測試涵蓋 Platform CI 的觸發路徑、Infra CI 的已知模板、`platformFileSamples` 與 `backendGoCIExcludedSamples`；`account` 的部署角色與禁止刪除 stack 的測試涵蓋兩個 photo-storage stack。
- PR 3：`aiparser` 與 `shared` 的介面測試確認匯入的名稱由 photo-storage 匯出、兩份模板都沒有 `PhotoBucketName` 參數、正式參數檔沒有 `PhotoBucketName`；`platform` 確認 photo-storage 匯出的名稱就是兩個後端匯入的名稱；`workflows` 的測試涵蓋 Platform CD 的 stack 清單與順序、略過說明的路徑、Deploy Test 的四個 stack 與順序，`deployTestProtectedParameters` 保留 `PhotoBucketName`（原本計畫移除；PR #88 的審查指出 Deploy Test 改為更新 `test-photo-storage` 後，它的測試 bucket 名稱仍是受保護值，所以保留）。

**失敗時**：

- PR 2 的 Backend CD 若因 export 仍被匯入而失敗，CloudFormation 自動回滾，bucket 仍在 `prod-photo-resources`；回到合併前檢查找出匯入方。
- 匯入變更集失敗：bucket 不受影響；依 `infra/README.md`「建立失敗的 stack」以 `naver-prod-deployer` 刪除失敗的 stack（資源保留）後重試。
- 漂移偵測有差異：不補 export，先修正模板（另開 PR 合併，平台版號不變）並以一般更新對齊，直到沒有差異。
- PR 3 在正式匯入完成前被合併（推論，未實測）：Platform CD 會嘗試建立 `prod-photo-storage`，因同名 bucket 已存在而失敗，stack 停在 `ROLLBACK_COMPLETE`，部署角色不能刪除 stack，要以 `naver-prod-deployer` 刪除後再匯入；兩個後端的 CD 因為匯入不到 export 而回滾，服務不受影響，匯入完成後重跑即可。預防：PR 3 的合併任務以正式匯入完成為前提。
- PR 3 的其他 CD 失敗：該 stack 自動回滾；export 已存在，修正後重跑即可。

## Risks / Trade-offs

- [bucket 不受任何 stack 管理的期間] → 只有 PR 2 的 Backend CD 完成到正式匯入完成，兩者在同一次 `naver-prod-deployer` 啟用期間連續進行，估計一小時內（估計值，以 PR 2 的 Backend CD 完成時間與 `prod-photo-storage` 匯入完成時間記錄實際長度）。這段期間暫停合併其他 PR（`infra/README.md`「重新匯入正式資源」的規定）。
- [移除 bucket 時刪除政策沒有生效] → AWS 文件寫明 `RetainExceptOnCreate` 在建立以外的操作等同 `Retain`；PR 2 先在測試演練確認 `DELETE_SKIPPED` 與 `head-bucket`，正式部署後再確認一次。正式 bucket 不是空的，CloudFormation 也無法刪除非空的 bucket。
- [匯入用的模板與實際設定不一致] → 屬性斷言原樣搬移；匯入後先做漂移偵測，沒有差異才補 export；測試演練先發現差異。
- [過渡參數在測試 stack 沒有給定] → 參數不接受空字串，Deploy Test 會在參數檢查就失敗，不會部署出錯誤的函式。
- [演練期間有人執行 Deploy Test] → 演練到合併之間暫停 Deploy Test；萬一被執行，各情況都會失敗回滾或只需重新演練（見決策「測試環境先演練，每一步都在合併前完成」）。
- [測試 photo-storage 只存在 stack 的值] → 測試 bucket 名稱與 `WebOrigin` 不在參數檔，stack 被刪除後若由 Deploy Test 重建，會建立新的空 bucket（名稱由 stack 名稱產生）且沒有 CORS，測試函式也會改用它；`infra/README.md` 的「受保護值」與「刪除測試 stack」寫明這兩個值。測試 bucket 的名稱仍以 `test-photo-resources-` 開頭，是建立時留下的名稱，不代表歸屬。
- [平台線同時部署兩個風險等級不同的 stack] → Platform CD 的略過說明以整個 `infra/platform` 資料夾為單位：bucket 的到期規則改了但沒 bump，之後一個只為 API Gateway bump 的版本會把到期規則一起部署（刪掉的物件無法回復），notice 也分不出是哪份模板有未發布的變更。記到 #81，在 #73 之前把略過說明拆成兩份模板各一行。
- [到期規則由平台線發版] → ZIP 的保存期在平台模板，預簽網址的效期在 Python 程式；拆服務時要寫明每個前綴的規則由誰審查。
- [`NaverTestDeployerPolicy` 的版本數上限] → 新增版本前先列出版本數，已滿就由帳戶擁有者刪除非預設的舊版本。

## Migration Plan

1. **準備**：帳戶擁有者以 `--profile naver-root` 擴充 `NaverTestDeployerPolicy`，並以 `naver-test-deployer` 逐一確認演練要用的動作都可執行（見決策「本機身分與使用者同意點」）。
2. **PR 1**：實作 → 暫停 Deploy Test → 測試演練 → 開 PR、CI 通過、依合併門檻處理審查 → 合併 → Backend Go CD 成功 → 恢復 Deploy Test。
3. **PR 2**：實作 → 暫停 Deploy Test → 測試演練（含匯入 `test-photo-storage`）→ 開 PR、審查。
4. **PR 2 合併與正式匯入**（同一次 `naver-prod-deployer` 啟用）：合併前檢查（`prod-PhotoBucketName` 沒有匯入方）→ 暫停其他 PR 的合併 → 合併 PR 2 → Backend CD 成功 → 驗收 → 以 `main` 上的模板匯入 `prod-photo-storage` → 漂移偵測 → 補上 export → 開啟 termination protection → 停用 `naver-prod-deployer` → 恢復 Deploy Test 與其他 PR 的合併。
5. **PR 3**：實作 → 暫停 Deploy Test → 測試演練 → 開 PR、審查 → 合併 → 三條 CD 成功 → 恢復 Deploy Test → 啟用 `naver-prod-deployer` 驗收後停用。
6. **封存**：另開 PR 執行 `/spectra-archive`。

**回復**：

- PR 1 部署後、PR 2 部署前：revert PR 1 並 bump Go 版號，Go 改回匯入 `prod-PhotoBucketName`（export 仍在）。
- PR 2 部署後：見決策「PR 2 部署後只能往前修正」。
- PR 3 部署後：export 與 bucket 都由 `prod-photo-storage` 管理；兩個後端的改動只是取得名稱的方式，值不變，需要時以新的 PR 修正。
