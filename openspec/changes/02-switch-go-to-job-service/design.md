## Context

- `01-add-job-service-write-operations` 讓任務服務（`<stack 名稱>-python-jobs`）提供 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail`，規則與 Go 現在的行為相同，`create`、`confirm_dispatch`、`reject_dispatch` 以 `next`（`dispatch`、`accepted`、`failed`）告訴呼叫端下一步；請求與回應範例在 `contracts/job/operations.json`。01 已於 2026-12-16 以 `backend-v2.3.2` 正式部署並封存，下文的「01 的決策」「01 的 design」都指 `openspec/changes/archive/2026-12-16-01-add-job-service-write-operations/design.md`。2.3.2 起，`complete`／`fail` 沒有成功時，任務服務印 `job_result_ignored`（`reason` 是 `not_processing` 時另帶已保存的 `status`）；以函式錯誤結束時先印 `job_result_failed`（`op`、`job_id`、`error_type`）。
- Go 現在以 `JobRepository`（`S3JobStore`：`CreateIfAbsent`、`Get`、`UpdateIfMatch`）直接讀寫 `jobs/`，提交（`apps/backend-go/submission.go`）與 worker（`apps/backend-go/worker.go`）各自判斷受理、期限並做條件寫入；`main.go` 的 `newRuntimeHandler` 必須有 `S3_BUCKET_NAME`。
- 派送（`apps/backend-go/dispatch.go`）以 Lambda 非同步呼叫自己，不重試（`aws.NopRetryer`），結果分成已確認、確定拒絕、結果不明三類；這部分不變。
- AI 解析器模板（`infra/ai-parser.yaml`）給 Go 角色 `jobs/*` 的 `s3:GetObject`、`s3:PutObject`（Sid `ReadAndWriteJobObjects`）與整個 bucket 的 `s3:ListBucket`（Sid `CheckJobObjectExistence`），Go 函式的 `S3_BUCKET_NAME` 匯入 `<環境>-PhotoBucketName`。任務服務的 ARN 已由 photo-resources 匯出為 `<環境>-JobServiceFunctionArn`（目前由 api-gateway 匯入）；測試角色的權限邊界 `naver-test-boundary` 已允許呼叫 `test-*` 函式，正式部署角色已能改 `prod-ai-parser-*` 角色的內嵌政策，所以帳戶基礎模板不必改。
- Go 的提交經 API Gateway 進來，整合逾時 30 秒；Go 函式逾時 360 秒；正式 stage 對 AI 路由節流每秒 2、突發 5。

## Goals / Non-Goals

**Goals:**

- Go 只經任務服務存取任務，提交與 worker 不再判斷受理、期限，也不做條件寫入；對外的 HTTP 狀態碼與訊息不變。
- 收回 Go 角色的所有 S3 權限與 `S3_BUCKET_NAME`，`jobs/` 的寫入者只剩照片函式（#69 處理）與任務服務。
- Go 的測試以 `contracts/job/operations.json` 確認客戶端組出的請求與對回應的解讀，和任務服務的實際回應一致。

**Non-Goals:**

- 任務服務的操作與規則（01）；`get`、`get_packageable` 的行為。
- 照片函式改經任務服務、一般任務沿用寫入操作（#69）。
- Go 的網址規則（`NormalizeBlogURL`）、派送分類、解析器與模型挑選。
- AI 路由的節流、Go 函式的記憶體與逾時、帳戶基礎模板。

## Decisions

### Go 經任務服務建立、認領與完成任務

**Supersedes**: add-go-agent-photo-parser / 固定 S3 任務契約

任務文件的格式不變：仍是 `contracts/job/cases.json` 固定的形狀，AI 任務以 `parser: "ai"` 標記、`expires_at` 記錄 UTC Unix 秒的期限，以可空的 `dispatch_confirmed_at`、`worker_claimed_at` 記錄派送確認與認領，缺少 AI 標記的舊任務照既有格式處理；01 另外加上 `worker_claim_token`、`worker_request_id`。改變的是寫入者：派送確認、認領、終態更新與逾期收斂都由任務服務以讀取時的 ETag 做條件寫入，Go 不再讀寫 `jobs/`；寫入競爭後重讀並保留已保存的終態，也在任務服務內完成。Go 在期限前 20 秒（`parserPublishReserve`）停止解析，期限之後送到的結果由任務服務改成逾時失敗。打包快取、排程與下載前仍以已保存的 `completed` 為準（打包服務經任務服務的 `get_packageable`）。

- 理由：擁有者 #70 與 2026-12-04 的計畫要求任務規則只有一份、任務服務是 `jobs/` 唯一的讀寫者。
- 替代方案：Go 只改用 `get` 讀任務、寫入照舊。不採用，見 proposal 的 Alternatives Considered。

### 提交去重與派送恢復改依任務服務的 next

**Supersedes**: add-go-agent-photo-parser / 提交去重與派送恢復

Web 每次主動送出 AI 解析時產生新的 UUID，以 `Idempotency-Key` 帶入該次提交的每一次重試；Go 以它當 `job_id` 呼叫任務服務的 `create`（01 的任務服務以 `IfNoneMatch: *` 建立）。派送結果仍分三類，Go 依任務服務的回應決定 HTTP 回應：

| 情況 | Go 呼叫 | 任務服務的結果 | Go 的回應 |
| --- | --- | --- | --- |
| 提交 | `create` | `next: dispatch` | 派送背景 worker，依下面三列 |
| 提交 | `create` | `next: accepted` | 202 與原任務 ID，不派送 |
| 提交 | `create` | `next: failed` | 500 與任務的錯誤說明（`failedJobResponse`） |
| 提交 | `create` | `conflict`，`field: "parser"` | 409「這次送出與先前的請求衝突，請重新送出一次。」 |
| 提交 | `create` | `conflict`，`field: "blog_url"` | 409「這次送出與先前另一篇文章的請求衝突，請重新送出一次。」 |
| 派送已確認 | `confirm_dispatch` | `next: accepted` 或 `failed` | 202，或 500 與錯誤說明 |
| 派送確定拒絕 | `reject_dispatch` | `next: failed` 或 `accepted` | 500 與錯誤說明，或 202 |
| 派送結果不明 | 不呼叫 | — | 可重試的 503，任務維持處理中 |
| 任何一次呼叫得到其他代號、被節流、函式錯誤、逾時、連線錯誤或回應形狀不對 | — | — | 可重試的 503（`serviceBusyResponse`），紀錄寫明操作與原因 |

- 已受理的任務重送回原 ID、已失敗回 500 與已保存的錯誤、處理中未逾期又沒有受理紀錄就重新派送、逾期未受理收斂為逾時失敗：這些判斷都在任務服務的 `create`（01 的決策「create 依重送規則回傳下一步 next」），重複派送由 `claim` 的認領代號去重，每個任務最多一次付費解析。已認領的 worker 中斷時由期限收斂，使用者可主動送出新任務。
- 和原決策的差異只有一處：確認派送時讀到「沒有受理紀錄的 `failed`」，原本回 503，現在回 500 與已保存的錯誤（01 的決策「confirm_dispatch 與 reject_dispatch 也回 next」）。
- 這個決策原本宣告取代的「固定 S3 任務契約與提交去重」在 `spectra decisions` 解析不到（它已拆成「固定 S3 任務契約」與本決策取代的這一則），這裡一併取代兩者。

### Go 的任務服務客戶端

- 新增 `job_service_client.go`：同步操作以 `RequestResponse`、`complete`／`fail` 以 `Event` 呼叫 `JOB_SERVICE_FUNCTION_NAME`（值是匯入的任務服務 ARN，和打包服務用的環境變數同名）。`main.go` 讀不到這個環境變數時，比照現在缺少 `S3_BUCKET_NAME` 的處理，提交回 503、worker 回錯誤。
- 同步呼叫關閉 SDK 自己的重試（`aws.NopRetryer`，和派送一致），每次呼叫最多等 15 秒（任務服務逾時 10 秒加 5 秒冷啟動，與 `jobs/client.py` 相同）；提交整體以 25 秒為上限（短於 API Gateway 的 30 秒），每次呼叫取 15 秒與剩下時間的較小者，用完就回 503，讓 Web 帶同一把 key 重送（三個操作對同一個請求重送都安全）。
- `claim` 結果不明時（被節流以外的呼叫失敗：逾時、連線錯誤、函式錯誤、回應不是 JSON 物件或形狀不對），worker 以同一個認領代號再呼叫一次：任務服務可能已寫入認領之後才逾時或失敗，同一個代號重送得到相同結果，避免任務已被認領卻沒有人解析。被節流時這次呼叫沒有執行，直接回錯誤讓 Lambda 重送事件。
- 非同步的 `complete`、`fail` 使用 SDK 預設的重試：同一個事件排進兩次時，任務服務以認領代號忽略第二次。整個呼叫（含 SDK 的重試）同樣以 15 秒與剩下時間的較小者為上限（實作 1.1 時決定）：worker 只在期限前保留 20 秒寫回，連線卡住時若沒有上限會等到 Lambda 逾時，重送的事件又會以 `already_claimed` 結束，付費結果就丟了。
- 錯誤分成兩種：任務服務回的規則錯誤（帶 `op`、`code`、`retryable` 與另帶的 `field`、`status`），以及呼叫本身失敗（節流、函式錯誤、逾時、連線錯誤、回應不是 JSON 物件或形狀不對），後者只記錄分類，不把回應內容或 ARN 寫進紀錄。不認得的錯誤代號（包括 Go 這六個操作不會收到的 `not_ready`）算呼叫失敗，不算規則錯誤：呼叫端無法對不認得的代號分支，結果和「其他代號」相同（提交回 503、worker 回錯誤），和 Python 的 `jobs/client.py` 一致。
- 名稱和 Python 一致、不縮寫：操作名稱、錯誤代號與下一步的型別沿用 `apps/backend/src/data_models.py` 的 `JobServiceOperation`、`JobServiceErrorCode`、`JobSubmissionNext`，常數以完整型別名稱為前綴（例如 `JobServiceOperationCreate`、`JobServiceErrorCodeNotFound`、`JobSubmissionNextDispatch`），兩邊對照閱讀與搜尋時找得到同一個名稱；Python 沒有對應的名稱（例如呼叫失敗的分類）也用完整單字。這條規則寫進 `apps/backend-go/README.md` 的「工具鏈與本機驗證」與 `apps/backend/CLAUDE.md` 的「開發慣例」（任務 1.6），以及 `apps/backend-go/CLAUDE.md` 的開發慣例（任務 1.7），三處寫法一致；Python 這邊只規範新寫或修改的程式，不為了改名去動既有程式（範圍外）。
- 每次呼叫印一行 `{"event": "job_service_call", "op", "job_id", "outcome", "duration_ms"}`，`outcome` 是 `ok`（同步呼叫成功）、`queued`（非同步呼叫已排進佇列；任務服務有沒有寫入，要看任務服務日誌的 `job_result_ignored` 與 `job_result_failed`）、錯誤代號或呼叫失敗的分類；呼叫失敗來自 AWS 的錯誤時另帶 `error_code`（AWS 錯誤代碼，例如 `AccessDeniedException`，只收英數字、底線、句點、連字號且不超過 64 字元的值）與 `error_http_status`，部署後才查得出是不是權限還沒生效（實作 1.1 時決定）。測試環境演練與正式確認都用它看延遲與結果。

### Worker 先檢查解析器，再認領，最後以非同步呼叫寫回

1. 解析器暫時無法使用（讀 secret 暫時失敗）：記錄分類、回錯誤讓 Lambda 重送，不呼叫任務服務，任務維持處理中。這一步排在認領之前，因為認領之後重送的事件會用新代號，拿不到同一個任務。
2. `claim`（帶 `parser: "ai"`、新的隨機認領代號、這次呼叫的 Lambda request id）：成功才往下；`already_claimed`、`not_processing`、`not_found` 結束且不回錯誤；`expired` 記一筆狀態為 `failed` 的任務合計紀錄後結束；被節流、以同一個代號再呼叫一次仍失敗，或其他代號（例如 `conflict`、`unavailable`）時回錯誤讓 Lambda 重送。
3. 解析器設定永久錯誤：送 `fail`，結果是「服務暫時無法解析這篇文章，請稍後再重新提交。」。
4. 認領回來的 `blog_url` 不是 `NormalizeBlogURL` 的結果（只有資料被改壞時才會發生）：送 `fail`，結果是「文章解析失敗，請稍後再重新提交。」，不解析。
5. 解析：期限取任務的 `expires_at` 與 Lambda 期限的較早者，再減 20 秒（不變）。解析到期送 `fail` 加 `timed_out: true`，由任務服務寫入逾時結果，Go 不再保留逾時訊息的副本（`expiredJobMessage` 移除）；其他解析失敗送 `fail` 與分類後的固定說明（`classifyParseFailure` 不變）；成功送 `complete`。
6. `complete` 的請求內容超過 256 KiB 時改送 `fail`，結果是「解析出來的照片資料太多，無法保存，請改用照片較少的文章。」並印 `result_too_large`。上限取 256 KiB 而不是 AWS 文件 2026 年列的非同步上限 1 MB，不依賴較新的上限；結果最多 200 個網址（`maxImageCandidates`），估計 30 KB 上下（估計值：每個網址約 150 字元），演練時記錄實際的請求大小確認。
7. 任務合計紀錄改成在 `complete`／`fail` 送出成功後記錄，狀態是送出的狀態；送出失敗時回錯誤、不記合計紀錄。任務服務之後若因逾期或任務已被收斂而忽略這個結果，任務服務的日誌有 `job_result_ignored`（任務已被收斂成失敗時是 `reason: "not_processing"`、`status: "failed"`）；任務服務以函式錯誤結束、交給 Lambda 重試時有 `job_result_failed`。

### Go 的測試改用任務服務替身與共用範例

- `helpers_test.go` 的記憶體 S3 任務儲存換成任務服務替身：測試指定每個操作要回的內容，替身記錄收到的請求；任務規則本身（受理、期限、條件寫入競爭）已由 01 的 Python 測試涵蓋，Go 不再重寫一份。
- `job_service_client_test.go` 讀 `contracts/job/operations.json`：對每個 Go 會呼叫的操作範例，以範例的輸入呼叫客戶端，比對組出的請求和範例的 `request` 相同，再把範例的 `response` 交給客戶端解讀，和 Go 測試裡以範例 `name` 為鍵的預期結果比對；範例沒有對應的預期結果時測試失敗，所以 01 新增範例時 Go 一定要跟著決定怎麼處理。
- 01 的共用範例沒有涵蓋 spec 範例表的每一列：`create` 重送遇到已認領或已完成的任務、`confirm_dispatch` 遇到已認領、沒有受理紀錄的已失敗或已逾期但還沒受理的任務、`reject_dispatch` 遇到已確認派送或已完成的任務，這 7 列成功結果，以及 `create` 的 `parser` 衝突，都還沒有範例。Go 依 `next` 與 `field` 決定回應，這幾種結果都會走到，所以任務 1.1 先在 `operations.json` 補 8 個範例（數值取主 spec `backend-job-service` 的 Replay outcomes 與 Dispatch outcomes 表），讓 Python 的 `tests/test_job_operation_contracts.py` 以任務服務的實際行為確認範例，Go 再以同一份範例確認解讀。只改共用範例，不改 Python 程式，也不升後端版號（`contracts/` 不在映像裡，不是 Backend CD 的部署內容）。
- `submission_test.go`、`worker_claim_test.go`、`observability_test.go`、`http_test.go`、`dispatch_test.go` 改以替身驗證「依任務服務的結果回應或採取下一步」；`job_state_test.go` 中只測 Go 自己狀態轉移的測試移除，對應的情境由 01 的 `tests/test_job_service_writes.py` 涵蓋。

### 兩個 PR：先切換並加上呼叫權限，再收回 Go 的 S3 權限

- 第一個 PR（Go patch）：程式改經任務服務，刪除 `S3JobStore`；模板給 Go 角色呼叫任務服務的 `lambda:InvokeFunction`（只有匯入的不帶版本 ARN）與 `JOB_SERVICE_FUNCTION_NAME`，暫時保留 `ReadAndWriteJobObjects`、`CheckJobObjectExistence` 與 `S3_BUCKET_NAME`。
- 第二個 PR（Go patch）：第一個 PR 正式部署並確認、而且至少過了 6 分鐘（Go 函式逾時 360 秒）後才合併，移除兩個 S3 Sid 與 `S3_BUCKET_NAME`，合約測試改成斷言 Go 角色沒有任何 S3 動作、模板沒有任何儲存桶名稱或 S3 ARN。
- 理由：沿用 `split-job-service` 的決策「兩個 PR：先加任務服務並切換，再收回打包服務的 jobs/* 權限」：同一次 stack 更新裡，函式的程式與角色的權限不保證同時生效，部署當下還在執行的舊 worker 會直接寫 `jobs/`。排隊中的背景事件由新程式處理，所以不必等 6 小時。
- 兩個 PR 都在 01 正式部署之後才合併：Go 呼叫的操作要先在任務服務上線（#70 的部署順序）。

### 合併前在測試環境演練，並預覽正式 stack 的變更清單

沿用 `split-job-service` 的決策「合併前在測試環境演練，並預覽正式 stack 的變更清單」，改用 Go 的 stack：每個 PR 合併前，先以 Deploy Test 部署分支（建置並推送兩個映像；模板仍取自 `main`），執行 `gh workflow disable deploy-test.yml`，再以 `naver-test-deployer` 用分支上的 `infra/ai-parser.yaml` 與 `infra/params/test-ai-parser.json` 更新 `test-ai-parser`（`GoImageUri` 沿用剛部署的值，`AnthropicSecretArn` 沿用 stack 既有的值），跑 AI 情境；合併後恢復 Deploy Test 並部署 `main`。合併前經擁有者同意暫時啟用 `naver-prod-deployer`，對 `prod-ai-parser` 建立不執行的變更清單，逐項說明後刪除，再停用金鑰並確認 `Inactive`；讀設定與日誌用 `naver-readonly`，輸出中的 ARN 與帳號 ID 一律遮蔽。

- 演練除了直接呼叫 API，也用 Claude in Chrome 操作本機 Web 開發伺服器（指向測試 API）走一次 AI 解析、相簿與全部下載，確認 Web 1.9.0 經新程式的實際體驗；要記錄的耗時、日誌、Web 截圖、網路請求與 console 訊息列在任務 1.8，第二個 PR 的演練（2.2）沿用同一份清單。

## Implementation Contract

**行為**

- `POST /api/photos/agent` 的狀態碼與回應內容不變（202、409 兩種訊息、500 與已保存的錯誤、可重試的 503），差異只有決策「提交去重與派送恢復改依任務服務的 next」寫明的一處。
- 背景 worker 依決策「Worker 先檢查解析器，再認領，最後以非同步呼叫寫回」的順序執行；每個任務最多一次付費解析；結果與失敗說明的文字不變，逾時結果由任務服務寫入。
- 第一個 PR 部署後，Go 不再讀寫 S3（程式沒有 S3 client）；第二個 PR 部署後，Go 角色沒有任何 S3 動作、函式沒有 `S3_BUCKET_NAME`。

**介面**

- 環境變數 `JOB_SERVICE_FUNCTION_NAME`（`Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"`）。
- Go 角色的新 Sid `InvokeJobService`：`lambda:InvokeFunction`，Resource 只有匯入的任務服務 ARN。
- `job_service_client.go` 的客戶端對六個操作各有一個方法；提交與 worker 只依賴它的介面（測試可替換）。`JobRepository`、`S3JobStore`、`ErrJobAlreadyExists` 等 S3 儲存的型別與錯誤移除；`Job` 與 `JobResult` 保留，用來解讀任務服務回傳的任務文件（多出的欄位忽略）。
- 紀錄：`job_service_call`（每次呼叫一行）；既有的 `result_too_large`、`parse_failed`、派送失敗、任務合計紀錄的欄位不變。

**失敗模式**

- 任務服務被節流、逾時或失敗時：提交回可重試的 503，worker 回錯誤讓 Lambda 重送；兩者都不把回應內容、ARN 或帳號 ID 寫進紀錄或回應。
- `complete`／`fail` 送出失敗時 worker 回錯誤；重送的事件會拿到 `already_claimed` 而結束，任務之後由期限收斂成逾時失敗。

**驗收**

- `apps/backend-go` 的 `go test ./...`、`go vet ./...` 在 devcontainer 內通過；`job_service_client_test.go` 涵蓋 `contracts/job/operations.json` 中六個操作的每個範例。
- `infra/contract` 的 `go test ./...` 與 `cfn-lint infra/ai-parser.yaml` 通過；第二個 PR 後 `grep -n "s3:\|S3_BUCKET_NAME\|PhotoBucketName" infra/ai-parser.yaml` 沒有輸出（註解也不再提到儲存桶）。
- 測試環境演練與正式確認的結果記錄在對應任務下。

**範圍**

- 範圍內：`apps/backend-go/`（含新建的 `apps/backend-go/CLAUDE.md`）、`infra/ai-parser.yaml`、`infra/contract/aiparser/` 與 `infra/contract/platform/exports_test.go` 中看守 AI 解析器模板與匯入對照的測試、`contracts/job/operations.json` 新增的 8 個範例、相關說明文件（含根目錄 `CLAUDE.md` 的元件清單）、Go 版號。改了 `infra/contract/platform/` 的測試會觸發 Platform CI，但不是平台的部署內容，不 bump 平台版號。
- 範圍外：Python 程式、Python 測試與 `infra/photo-resources.yaml`（01 與 #69）、API Gateway 模板、帳戶基礎模板、Web 程式。

## Risks / Trade-offs

- [AI 提交多了兩次同步呼叫（`create`、`confirm_dispatch`），任務服務冷啟動時提交變慢] → 提交整體 25 秒上限，超過回 503 由 Web 帶同一把 key 重送；演練時記錄閒置 15 分鐘後的提交耗時，超過 15 秒時停下來重新評估（例如任務服務的精簡映像）。
- [第一個 PR 部署當下，新程式可能早於呼叫權限生效，短時間內提交回 503、worker 被 Lambda 重送] → 503 由 Web 帶 key 重送；worker 的重送用新代號認領，第一次沒有認領成功所以不受影響。部署後確認 `job_service_call` 沒有持續的 `AccessDenied` 分類。
- [AI 路徑多依賴任務服務的並行名額（帳戶上限 10）：一次提交同時佔 Go 與任務服務各 1 個] → 呼叫都很短。觀察方式沿用 01 修正後的三個訊號（01 的 design Risks 第三項，`apps/backend/CLAUDE.md` 的「觀察被丟掉的付費結果」寫同一份查詢）：
  1. 任務服務日誌群組以 Logs Insights 查 `event = "job_result_ignored" and op = "complete" and (reason = "expired" or (reason = "not_processing" and status = "failed"))` 的筆數，也就是被丟掉的付費結果；`status = "completed"` 的 `not_processing` 是同一個代號重複送達，不算。
  2. 同一個日誌群組查 `event = "job_result_failed" and op = "complete"` 的筆數，也就是以函式錯誤結束、交給 Lambda 重試的結果。
  3. 任務服務的 Lambda 指標 `Throttles`、`Errors`、`AsyncEventsDropped`。

  任務 1.10 與 2.4 部署後各確認一次，而且每次都在正式環境實際送一篇 AI 解析：01 上線時還沒有呼叫者，正式確認只涵蓋 `get`，查詢是 0 筆不代表寫入路徑（`create`、`confirm_dispatch`、`claim`、`complete`）在正式環境跑過（PR #168 的審查建議）。
- [`complete` 送出後，被節流的非同步事件可能拖過期限，任務改成逾時失敗] → 同 01 的取捨，Go 在期限前 20 秒停止解析。
- [回復時順序錯誤] → 見 Migration Plan；`infra/README.md` 的「回復的下限」加上兩列。

## Migration Plan

1. 第一個 PR（Go patch，2026-12-16 為 1.0.6 → 1.0.7）：01 正式部署並確認後才合併。任務 1.1 到 1.6 實作；1.7 新建 `apps/backend-go/CLAUDE.md`；1.8 測試環境演練；1.9 預覽正式變更清單（預期只有修改 `GoRole`、`GoFunction`，沒有替換）；合併後 Go CD 部署，1.10 確認。
2. 第二個 PR（Go patch，1.0.7 → 1.0.8）：第一個 PR 正式部署並確認、至少 6 分鐘後才合併。2.1 實作；2.2 測試環境演練；2.3 預覽正式變更清單（預期只有修改 `GoRole`、`GoFunction`）；合併後 2.4 確認。
3. 回復：
   - 第二個 PR 有問題：revert 第二個 PR 並 bump Go patch，Go 角色拿回 S3 權限。
   - 第一個 PR 有問題：先 revert 第二個 PR（如果已合併），再 revert 第一個 PR，各自 bump Go patch；順序不能反，第一個 PR 被 revert 後舊程式直接讀寫 `jobs/`，需要第二個 PR 收回的權限。
   - 第一個 PR 上線後，後端（Python）不能回復到 01 之前的版本：任務服務會把 Go 呼叫的操作當成無法辨識的請求，所有 AI 提交都回 503；非同步送出的 `complete`／`fail` 也被當成無法辨識的請求，而 01 之前的程式不印 `job_result_ignored`，也不印 `job_result_failed`，付費解析的結果會被默默丟掉，任務在期限後變成逾時失敗，Go 的 `job_service_call` 只會記 `queued`。
