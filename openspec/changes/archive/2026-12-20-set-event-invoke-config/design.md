## Context

- 會收到非同步事件（`InvocationType: Event`）的函式有四支，呼叫端都已確認：
  - `PythonFunction`（擷取 worker）：任務服務提交任務後，以 `workers.invoke_async_by_name` 派送擷取工作（`apps/backend/src/jobs/submission.py`）。
  - `PackagerFunction`（打包服務）：`packager.service` 建立打包文件後，以 `workers.invoke_async` 派送給自己。
  - `JobServiceFunction`（任務服務）：擷取 worker（`apps/backend/src/jobs/client.py`）與 AI 解析（`apps/backend-go/job_service_client.go` 的 `invokeAsync`）以非同步方式送 `complete`／`fail`。任務服務的其他呼叫都是同步的，API Gateway 的請求也是同步的，不受這項設定影響。
  - `GoFunction`（AI 解析）：`apps/backend-go/dispatch.go` 的 `LambdaDispatcher.Dispatch` 派送給自己。
- 四支函式都沒有設定 `EventInvokeConfig`，沿用 Lambda 的預設：函式出錯時再重試 2 次，事件最多保留 6 小時（21600 秒）。AWS 文件寫明：被節流（429）或系統錯誤（5xx）的事件會放回佇列，一直重試到事件過了最長保留時間；過期或重試用完的事件會被丟掉，算進 `AsyncEventsDropped` 指標；同一個事件也可能送來不只一次。
- 四支函式處理的工作都有期限，期限到了之後送到的事件不會做任何事：
  - 任務：建立後 480 秒（`apps/backend/src/jobs/service.py` 的 `SUBMISSION_LIFETIME_SECONDS`）。擷取 worker 與 AI 解析認領時得到 `expired`；任務服務收到逾期任務的 `complete`／`fail` 時，把任務寫成逾時失敗，不保存送來的結果。
  - 打包：建立後 180 秒（`apps/backend/src/packager/service.py` 的 `PACKAGE_LIFETIME_SECONDS`）。打包 worker 認領時得到 `deadline_passed`，把打包收斂成 1004 的失敗。
- 重試與重複送達都不會重做工作：四支函式的 worker 開始時都先認領，重試或重複送達的事件看到已被認領就結束（擷取 worker 與 AI 解析經任務服務的 `claim`，打包 worker 經 `packager.service.claim_package`）。有幾種失敗刻意以錯誤結束、交給 Lambda 重試：
  - 擷取 worker：認領被節流或回 `unavailable`。
  - AI 解析：讀 secret 暫時失敗、認領被節流。
  - 打包 worker：認領時讀寫打包文件遇到 S3 錯誤（#208 第 2 項）。
  - 任務服務：`complete`／`fail` 連續被搶先或遇到 S3 錯誤，印 `job_result_failed` 後以函式錯誤結束。
- 帳戶基礎模板 `infra/account-bootstrap.yaml` 的兩個 CloudFormation 執行角色，管理函式的三個 statement（正式的 `ManageProdFunction`、`ManageProdPrefixedFunctions`，測試的 `ManageTestFunctions`）都有 `lambda:Get*` 與 `lambda:List*`，沒有建立、更新、刪除非同步呼叫設定的動作。這份模板改動前是 50,812 位元組（2026-12-20 量測），直接送出的上限是 51,200 位元組，只剩 388 位元組。
- `naver-readonly` 沒有 `lambda:ListFunctionEventInvokeConfigs`、`lambda:ListFunctions` 與 `cloudformation:DescribeType` 的權限（2026-12-20 實測 AccessDenied），所以目前無法確認正式函式是否已有在模板之外設定的非同步呼叫設定。
- 使用者 2026-12-20 確認：四支函式重試次數都維持 2、事件最長保留時間設成各自的期限、不設定失敗時的轉送目的地。

## Goals / Non-Goals

**Goals:**

- 四支函式的非同步呼叫設定寫在模板裡，受版控、漂移偵測看得到。
- 事件在佇列裡最多保留到它處理的工作的期限，之後就丟掉，不再等 6 小時。
- 合約測試把事件最長保留時間和 Python 的期限常數綁在一起，改了一邊沒改另一邊時 CI 失敗。
- 兩個 CloudFormation 執行角色能建立、更新與刪除各自環境函式的這項設定。

**Non-Goals:**

- **不改重試次數**：四支函式維持 2 次，理由見決策「重試次數維持 2 次」。#208 第 2 項（打包 worker 在函式內以同一個認領代號重試認領）不在這次的範圍，仍留在 #208。
- **不設定失敗時的轉送目的地**（SQS、SNS、EventBridge、Lambda 或 S3），也不設定 dead-letter queue，理由見決策「不設定失敗時的轉送目的地」。
- **不改任何 Python 或 Go 的執行邏輯**：只改 `apps/backend/src/jobs/api.py` 的一段 docstring，以及 `apps/backend/src/jobs/service.py`、`apps/backend/src/packager/service.py` 兩個期限常數旁的註解。
- **不改 `naver-readonly` 的權限**：它是 Identity Center 的權限集，不在這個 repo 管理。
- **不改 `naver-test-boundary`**：權限邊界只限制測試 Lambda 執行時的權限，和 CloudFormation 執行角色管理函式設定無關。
- **不重畫 `.archify/` 的架構圖**：圖上沒有畫非同步呼叫的設定。

## Decisions

### 四支函式都以 EventInvokeConfig 明確設定非同步呼叫

**Supersedes**: expire-and-claim-packages / 不設定 EventInvokeConfig

`infra/photo-resources.yaml` 替三支函式、`infra/ai-parser.yaml` 替 Go 函式各加一個 `AWS::Lambda::EventInvokeConfig`，`FunctionName` 用 `!Ref` 指向函式、`Qualifier` 是 `$LATEST`（這些函式沒有發佈版本或別名，呼叫端都呼叫未限定的函式名稱或 ARN）。

- 被取代的決策當時有三個理由，現在都已處理：
  - 理由一（單獨設定不能讓停住的打包變成失敗）：期限、逾期收斂與認領已經上線，這次的設定是在那之上補齊，不是取代。
  - 理由二（`MaximumRetryAttempts: 0` 省得不多）：這次重試次數維持 2，不依賴這個理由。
  - 理由三（執行角色沒有權限）：這次先改帳戶基礎模板，見決策「以萬用字元動作 lambda:*FunctionEventInvokeConfig 放行執行角色」。
- change `expire-and-clean-regular-extraction` 的決策「不設定 EventInvokeConfig，不調高暫存空間」裡關於 `EventInvokeConfig` 的那一半也被這個決策取代；它關於 `EphemeralStorage` 的那一半仍然有效，所以不在這裡以 Supersedes 標成整條失效。
- 替代方案：只替打包服務設定（#195 的直接相關者）。不採用：四支函式有同樣的預設、同樣的維運成本，分開處理會留下三支看不見的預設。

### 重試次數維持 2 次

四支函式的 `MaximumRetryAttempts` 都是 2，和 Lambda 的預設相同，行為不變。

- 重試與重複送達的事件都在認領時結束，代價只有一次讀取（打包 worker 在測試環境實測 Duration 444 ms，2026-12-20）。
- Context 列出的幾種失敗本來就靠 Lambda 重試補做；改成 0 之後，這些失敗都不會再補做。
- 替代方案：
  - **打包服務設 0，其餘 2**：要先做 #208 第 2 項，否則認領時的 S3 錯誤一定讓打包等期限收斂成 1004。打包的 spec 與 design 裡「Lambda 會再重試」的說法也要跟著改。不採用。
  - **全部設 0**：四支 worker 都要先補上函式內的重試，範圍大很多。不採用。

### 事件最長保留時間等於處理對象的期限

- `PythonFunction`、`JobServiceFunction`、`GoFunction` 的 `MaximumEventAgeInSeconds` 是 480，等於 `SUBMISSION_LIFETIME_SECONDS`。
- `PackagerFunction` 的 `MaximumEventAgeInSeconds` 是 180，等於 `PACKAGE_LIFETIME_SECONDS`。
- 為什麼等於期限一定安全：四個呼叫端都在任務或打包建立之後才把事件排進佇列（提交後派送、建立打包文件後派送、認領之後才寫回、提交後派送），所以事件在佇列裡的時間不會超過它處理的工作已經存在的時間。事件待滿期限時，工作一定已經逾期，送到也只會被判定逾期。
- 兩個值都在 Lambda 允許的範圍內（60 到 21600 秒）。
- 部署之後，排隊中的舊事件最多留 8 分鐘（打包 3 分鐘），以後的部署不必再考慮 6 小時內的舊事件。
- 替代方案：
  - **維持 6 小時，只寫明**：行為不變，部署前仍要考慮 6 小時內的舊事件。不採用。
  - **全部統一設 600 秒**：設定單純，但打包的事件多留 7 分鐘沒有用處，也失去「等於期限」這條容易檢查的規則。不採用。
  - **比期限短**：會丟掉工作還沒逾期的事件。被節流的擷取 worker 事件在期限前丟掉，任務就沒有機會執行。不採用。

### 不設定失敗時的轉送目的地

不設定 `DestinationConfig`，被丟掉的事件以 Lambda 指標 `AsyncEventsDropped` 觀察。

- 被丟掉的事件對應的任務或打包，都會在期限到時由狀態查詢收斂成失敗，使用者看到的結果和事件送到後被判定逾期相同。
- 事件內容含文章網址（擷取 worker）與擷取結果（`complete`），存進佇列等於在 log 之外多保存一份；這和 #143「正式環境的 log 不記完整事件與完整網址」的方向不一致。
- 替代方案：每支函式加一個 SQS 失敗佇列。要多一個資源、執行角色的 `sqs:SendMessage` 權限與保留期限，還要有人定期去看。不採用。

### 以萬用字元動作 lambda:*FunctionEventInvokeConfig 放行執行角色

`ManageProdFunction`、`ManageProdPrefixedFunctions`、`ManageTestFunctions` 三個 statement 各加一個動作 `lambda:*FunctionEventInvokeConfig`，資源沿用各 statement 原本的函式 ARN（含 `:*` 的限定 ARN）。

- 這個萬用字元只對到 Lambda 的四個動作：`PutFunctionEventInvokeConfig`、`UpdateFunctionEventInvokeConfig`、`DeleteFunctionEventInvokeConfig`、`GetFunctionEventInvokeConfig`（後者原本就由 `lambda:Get*` 涵蓋）。CloudFormation 建立、更新、刪除與讀取這個資源時需要的動作都在裡面，不必依賴無法用 `naver-readonly` 查詢的資源類型 handler 權限清單。
- 模板大小：三行動作共 162 位元組（每行 18 個空白縮排加 `- lambda:*FunctionEventInvokeConfig` 與換行），加上兩處註解補的 51 位元組，加入後是 51,025 位元組（2026-12-20 量測），剩 175 位元組。逐一列出三個明確動作要約 486 位元組，會超過上限，得另外精簡註解或改成經 S3 上傳。實際大小由 `TestTemplateFitsInlineTemplateLimit` 把關。
- 執行角色本來就用 `lambda:Get*`、`lambda:List*` 這類萬用字元動作；禁止萬用字元動作的測試只針對兩個部署角色（`TestDeploymentRolesGrantOnlyDeploymentActions`）與權限邊界，不影響執行角色。
- 註解只在 statement 既有的說明後面補幾個字，避免吃掉剩下的位元組。

### 期限常數以共用的讀取函式從 Python 原始碼讀出

把 `infra/contract/shared/package_lifetime_test.go` 的 `readPackageLifetimeSeconds` 一般化成 `infra/contract` 套件的 `ReadPythonIntegerConstant(sourceName, constantName string, source []byte) (int, error)`，`shared` 與 `aiparser` 兩個測試套件都用它讀期限常數。

- 寫法規則沿用原本的函式：常數必須剛好有一行寫成 `<名稱> = <整數>`（行首不縮排、沒有型別註記與行尾註解、值沒有前導零），沒有這一行、有不只一行在設定它、數字太大時都回傳寫明檔案、常數名稱與改法的錯誤。
- 錯誤訊息裡的改法說明從打包期限專用的寫法改成通用的 `` `<名稱> = <整數>` ``；另外新增常數名稱的檢查，名稱不是合法的 Python 識別字時直接回傳錯誤。
- `TestPackageLifetimeOutlastsPackagerTimeout` 與 `TestPackageLifetimeExamples` 改用它，判斷結果不變。
- 替代方案：
  - 在 `aiparser` 另寫一份讀取函式。兩份規則會分歧。不採用。
  - 合約測試直接寫死 480 與 180，不讀 Python。改了期限常數時 CI 看不出來。不採用。

### 非同步呼叫設定歸為可由模板重建的附屬資源

`infra/contract/deletion.go` 的 `deletionClassification` 加上 `AWS::Lambda::EventInvokeConfig`，類別是 `deletionDefault`（不設 `DeletionPolicy`）。它不持有資料，也沒有對外識別；從模板移除時就該從函式上移除，回到 Lambda 的預設。

### 分兩個 PR，帳戶基礎模板先部署

- **第一個 PR**：只改 `infra/account-bootstrap.yaml`、`infra/contract/account` 的測試與 `infra/README.md` 的帳戶基礎 stack 說明。不升任何版號（帳戶基礎模板不屬於四條發版線，合約測試只在 CI 執行）。合併後由帳戶擁有者以 `--profile naver-root` 暫時啟用 `naver-prod-deployer`，照 `infra/README.md` 的「部署帳戶基礎 stack」在本機建立變更集、審閱後執行，用完立刻停用金鑰。執行前要再次徵求擁有者同意。
- 同一段時間內，用 `naver-prod-deployer` 查四支正式函式與四支測試函式目前有沒有非同步呼叫設定（`aws lambda list-function-event-invoke-configs`）。有的話，CloudFormation 建立同一個設定時會失敗，要先記錄它的值並決定刪除或改用匯入，再開第二個 PR。
- **第二個 PR**：改兩個模板、合約測試與文件，升後端與 Go 的版號，見決策「版號：後端與 Go 各升 patch」。合併前在測試環境演練：Deploy Test 一律用 `main` 的模板，部署不到分支上的新設定，所以照 `infra/README.md` 既有的做法（打包服務拆分、Go 改經任務服務），以 Deploy Test 部署分支建置映像後暫停 Deploy Test，在本機以 `naver-test-deployer` 用分支模板更新 `test-photo-resources` 與 `test-ai-parser`，合併後恢復 Deploy Test 並部署 `main`（使用者 2026-12-20 確認）。
- 替代方案：一個 PR，合併前以分支上的帳戶基礎模板部署（比照 `split-packaging-service`）。不採用：那次是因為不先部署就會讓之後所有後端部署失敗；這次分開不會讓任何部署失敗，照一般做法「合併後部署」就好。

### 版號：後端與 Go 各升 patch

- **後端**：`infra/photo-resources.yaml` 屬於後端的部署內容，升 patch。基準是開第二個 PR 當時 `origin/main` 上 `apps/backend/pyproject.toml` 的版號（2026-12-20 是 3.1.2，預期 3.1.3）。在 devcontainer 的容器內的 `apps/backend` 執行 `uv version --bump patch`，同時更新 `uv.lock`。
- **Go**：`infra/ai-parser.yaml` 屬於 Go 的部署內容，升 patch。基準同上（2026-12-20 是 1.0.11，預期 1.0.12），改 `apps/backend-go/VERSION`。
- 理由：使用者看不到任何行為變化（被丟掉的事件原本也只會被判定逾期），屬於 patch。
- 平台與 Web 不升版。

## Implementation Contract

**行為**

- 部署後，四支函式的非同步呼叫設定如 spec 的範例表「Settings per function」：重試 2 次、事件最長保留 480 或 180 秒、沒有轉送目的地。
- 事件在佇列裡待滿最長保留時間就被丟掉，算進該函式的 `AsyncEventsDropped`；它處理的任務或打包由狀態查詢在期限到時收斂成失敗。
- 函式出錯時的重試、被節流時的重送、認領時的略過，都和現在相同。

**模板的資源**

| 模板 | 新資源的邏輯名稱 | `FunctionName` | `MaximumEventAgeInSeconds` |
| --- | --- | --- | --- |
| `infra/photo-resources.yaml` | `PythonEventInvokeConfig` | `!Ref PythonFunction` | 480 |
| `infra/photo-resources.yaml` | `PackagerEventInvokeConfig` | `!Ref PackagerFunction` | 180 |
| `infra/photo-resources.yaml` | `JobServiceEventInvokeConfig` | `!Ref JobServiceFunction` | 480 |
| `infra/ai-parser.yaml` | `GoEventInvokeConfig` | `!Ref GoFunction` | 480 |

- 四個資源都是 `Qualifier: $LATEST`、`MaximumRetryAttempts: 2`，沒有 `DestinationConfig`，沒有 `DeletionPolicy`、`UpdateReplacePolicy` 與 `Condition`。
- `PackagerFunction` 上「為什麼不設定 `EventInvokeConfig`」的註解，換成指向 `PackagerEventInvokeConfig` 的說明；每個新資源上方的註解寫明重試次數與保留時間的理由，以及對應的 Python 常數。

**合約測試**

- `infra/contract/python_constant.go`：`ReadPythonIntegerConstant`，規則見決策「期限常數以共用的讀取函式從 Python 原始碼讀出」；`infra/contract/python_constant_test.go` 以內嵌樣本覆蓋讀得到、沒有那一行、寫法不對、不只一行、數字太大與名稱不合法。
- `infra/contract/event_age.go`：`CheckEventAgeMatchesLifetime`，比對保留時間與期限，太短或太長時以寫出 Python 檔案、常數、模板、設定與函式的訊息失敗；`shared` 與 `aiparser` 兩個套件共用它，`infra/contract/event_age_test.go` 以內嵌樣本覆蓋相等、太短、太長，以及屬性缺少或不是字串形式的整數。
- `infra/contract/deletion.go` 的刪除政策分類表加上 `AWS::Lambda::EventInvokeConfig`（預設刪除），`infra/contract/deletion_test.go` 以樣本檢查沒有 `DeletionPolicy`、`Delete` 通過，`Retain`、`RetainExceptOnCreate` 回報不符。
- `infra/contract/shared/event_invoke_config_test.go`：
  - 兩個環境的 photo-resources 都剛好有三個 `AWS::Lambda::EventInvokeConfig`，各自指向一支函式，值如上表。
  - 事件最長保留時間等於從 Python 原始碼讀到的常數；不相等時的訊息寫出 Python 檔案、常數、模板與函式。
  - spec 範例表「lifetime and event age」的四列以內嵌樣本檢查。
- `infra/contract/aiparser/event_invoke_config_test.go`：兩個環境的 ai-parser 剛好有一個，指向 `GoFunction`，值如上表，保留時間等於 `SUBMISSION_LIFETIME_SECONDS`。
- `infra/contract/shared/photo_resources_test.go` 與 `infra/contract/aiparser/ai_parser_test.go` 裡「模板剛好定義這些資源」的檢查加入新資源；新資源不列進「持有資料或對外識別」的清單。
- `infra/contract/account/account_bootstrap_test.go` 新增一個測試，以 spec 範例表「Requests per execution role」的六列，對 `lambda:PutFunctionEventInvokeConfig`、`lambda:UpdateFunctionEventInvokeConfig`、`lambda:DeleteFunctionEventInvokeConfig` 各檢查一次允許或拒絕。

**失敗模式**

- 期限常數改了、模板沒改（或反過來）：`event_invoke_config_test.go` 失敗，訊息說明兩個值與改法。
- 帳戶基礎模板超過 51,200 位元組：`TestTemplateFitsInlineTemplateLimit` 失敗。
- 第二個 PR 先於帳戶基礎 stack 部署：CloudFormation 建立 `AWS::Lambda::EventInvokeConfig` 時因執行角色沒有權限而失敗，stack 回復到更新前的狀態。所以第二個 PR 的任務都排在帳戶基礎 stack 部署之後。
- 函式已有在模板之外設定的非同步呼叫設定：建立時失敗，stack 回復；由第一個 PR 部署時的預先檢查避免。

**驗收**

- `infra/contract` 底下 `go test ./...` 全部通過，cfn-lint 對兩個模板與帳戶基礎模板沒有錯誤。
- 帳戶基礎 stack 的變更集只有兩個執行角色（`naver-cfn-exec-prod`、`naver-cfn-exec-test`）是 Modify，`Replacement` 是 `False`；部署角色可能因 `!GetAtt` 引用而出現 Modify（`infra/README.md` 已說明的正常現象）。
- 測試環境以第二個 PR 的分支模板在本機更新兩個測試 stack 後，`test-photo-resources` 有三個、`test-ai-parser` 有一個 `AWS::Lambda::EventInvokeConfig` 是 `CREATE_COMPLETE`（`aws cloudformation describe-stack-resources`），測試環境各跑通一篇一般任務、一篇 AI 任務與一次打包。
- 正式環境合併後，Backend CD 與 Backend Go CD 成功，正式 stack 的新資源是 `CREATE_COMPLETE`，正式各跑通一篇一般任務、一篇 AI 任務與一次打包。

**範圍**

- 在範圍內：兩個模板的四個新資源、帳戶基礎模板的三個動作、上面列出的合約測試、文件、兩個版號。
- 不在範圍內：Goals / Non-Goals 列出的項目；任何 Python 或 Go 的執行邏輯。

## Risks / Trade-offs

- [正式函式已有在模板之外設定的非同步呼叫設定，CloudFormation 建立時衝突] → 第一個 PR 部署時以 `naver-prod-deployer` 預先檢查；`infra/README.md` 的匯入盤點清單本來就列了 `EventInvokeConfig`，匯入時沒有記錄非預設值，預期不存在（推論，以預先檢查確認）。
- [被丟掉的 `complete` 不再出現在「被丟掉的付費結果」的第一個訊號] → 任務服務的 `complete` 事件在佇列待滿 480 秒才會被丟掉，這時任務一定已經逾期；原本送到時會印 `job_result_ignored`（`reason` 是 `expired`），現在改成只算進 `AsyncEventsDropped`。`apps/backend/CLAUDE.md` 的「觀察被丟掉的付費結果」第三個訊號跟著改寫，說明 `AsyncEventsDropped` 也包含這種情況。
- [被丟掉的擷取 worker 與 AI 解析事件不再留下 `extraction_skipped`（`expired`）或 `job_summary` 的紀錄] → 這些事件原本也什麼都不做；改由 `AsyncEventsDropped` 看數量，任務的失敗由狀態查詢的收斂記錄。
- [帳戶基礎模板只剩 175 位元組（2026-12-20 量測，51,025／51,200）] → 只加三行動作，註解只補幾個字；之後要再加權限時，`infra/README.md` 的模板大小說明會提醒要先精簡或改成經 S3 上傳。
- [部署帳戶基礎 stack 要暫時啟用 `naver-prod-deployer`] → 只在擁有者同意後進行，審閱變更集後才執行，用完立刻停用金鑰。

## Migration Plan

1. 第一個 PR 合併後，部署帳戶基礎 stack，並預先檢查八支函式的既有設定（決策「分兩個 PR，帳戶基礎模板先部署」）。
2. 第二個 PR 以 Deploy Test 部署到測試環境並驗證，合併後由 Backend CD（`backend-v3.1.3`，預期）與 Backend Go CD（`backend-go-v1.0.12`，預期）部署正式環境。兩條線互不依賴，部署先後不影響結果。
3. 回復：revert 第二個 PR 並升版號，CloudFormation 刪除四個 `AWS::Lambda::EventInvokeConfig`，函式回到 Lambda 的預設。回復要用到 `lambda:DeleteFunctionEventInvokeConfig`，所以帳戶基礎模板的權限要在第二個 PR 的回復之後才能拿掉；只回復第二個 PR 時，帳戶基礎模板不必動。
