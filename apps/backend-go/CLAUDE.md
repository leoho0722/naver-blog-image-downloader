# Backend Go 開發指引

> API 介面、環境變數、回應碼與 CI/CD 摘要請參閱 [README.md](README.md)。
> 基礎設施與部署（CloudFormation 模板、參數檔、回復程序、發版檢查清單）請參閱 monorepo root 的 [infra/README.md](../../infra/README.md)。
> 共用規範（正體中文註解、Conventional Commits、版號管理、Spectra SDD）請參閱 monorepo root [CLAUDE.md](../../CLAUDE.md)。

## 專案概述

Naver 部落格的 AI 照片解析服務，部署於 AWS Lambda（容器映像，自訂執行環境 `provided:al2023`，入口是 `bootstrap`，`x86_64`；函式記憶體 2048 MB、逾時 360 秒，寫在 `infra/ai-parser.yaml`）。一支函式同時扮演兩個角色：

- **提交入口**：處理 HTTP API v2 的 `POST /api/photos/agent`（請求帶 `Idempotency-Key` 與 `blog_url`），驗證請求、經任務服務建立任務，再派送背景事件，回 202、4xx 或可重試的 503。
- **背景 worker**：提交入口以非同步 Invoke 呼叫自己，worker 經任務服務認領任務、讀 Naver 文章、請 Claude 從候選圖片挑出正文照片、由 Go 驗證選中的照片，最後經任務服務把結果寫回任務。

**Go 不直接讀寫 S3**（程式自 1.0.7 起，模板自 1.0.8 起）：任務的建立、認領、派送記錄與結果寫回，都經 Python 的任務服務函式（`<stack 名稱>-python-jobs`）的六個操作，任務規則（受理、期限、條件寫入、競爭時重讀）只在任務服務裡有一份；Go 的程式沒有 S3 用戶端，函式設定沒有 `S3_BUCKET_NAME`，Go 角色也沒有任何 S3 權限。任務文件的格式與 Python、Web 共用（`contracts/job/cases.json`），Web 建立任務後透過 Python 後端的狀態查詢讀同一份文件。

所有程式都在同一個 `main` 套件（Go 版本見 `go.mod`，Dockerfile 以 Go 1.27.4 建置），沒有子套件。兩個環境（測試與正式）共用同一份模板 `infra/ai-parser.yaml`，版號放在 `apps/backend-go/VERSION`，正式環境由 Backend Go CD 部署。

## 程式結構

所有原始碼與測試都在 `apps/backend-go/` 的根目錄，一個檔案一個職責，14 個正式檔、17 個測試檔。層次名稱與 Python 後端（`apps/backend`）相同；Go 沒有「儲存」層，任務一律經任務服務。

| 層次 | 檔案 | 職責與主要型別、函式 |
| --- | --- | --- |
| 入口 | `main.go` | Lambda 入口。`lambdaHandler.Handle` 依事件有沒有 `_worker_type` 分流：有就交給 `Worker.Handle`，沒有就當成 API Gateway 請求交給 `Submitter.Handle`。`newRuntimeHandler` 讀 `JOB_SERVICE_FUNCTION_NAME`、建立 Lambda 用戶端、任務服務客戶端、派送器與 worker；`assembleHandler` 把提交入口與 worker 接在一起（兩邊共用同一個客戶端與同一份解析器狀態）。初始化失敗時 `main` 只記錄原因並以空的處理器啟動：提交請求回 503，背景事件回傳 `ErrParserUnavailable`，不讓函式反覆啟動失敗 |
| 入口 | `http.go` | 提交入口的 HTTP 部分。`Submitter.Handle` 依序檢查事件版本（只收 2.0）、路徑（`matchesAgentPhotoPath` 先拿原始路徑比對完整的 `agentPhotoPath`，不符才由 `requestPathWithoutStage` 去掉 stage 前綴再比對，所以 stage 叫 `api` 時 `/api/photos/agent` 不會被當成前綴裁掉）、方法（不是 POST 回 405 並帶 `Allow: POST`，程式裡的標頭名稱常數是小寫的 `allowHeaderName`）、依賴與解析器就緒，再交給 `parseSubmissionRequest`（本文 16 KiB 上限；先讀完第一個 JSON 值，再逐一讀成員，數字以原文讀入、落單代理字元的跳脫以標準庫的 `IsValid` 判斷；只接受一個小寫的 `blog_url`，任何一層都不能有重複的名稱；`Idempotency-Key` 必須是 UUID；順序與代碼見「請求本文的檢查與錯誤代碼」）與 `NormalizeBlogURL`（正規化成 `https://blog.naver.com/{blogId}/{logNo}`；`url.Parse` 之前先做 `checkBlogURLSpelling` 整串檢查，規則見「文章網址規則」；「是哪一篇文章」由共用函式 `postIdentityFromArticleURL` 判斷，`article.go` 也呼叫它）。回應用 `acceptedResponse`、`failedJobResponse`、`errorResponse` 組出；每個 400 都經 `rejectInvalidRequest`：`error` 是白話說明加上「（錯誤代碼：N）」（`submissionRejectionMessage`），`submit_rejected` 另外帶 `error_code` 與 `error_meaning`；沒有受理時 `reject`／`busy` 寫一筆 `submit_rejected` 紀錄，原因代號是 `submitReason*` 常數。使用者看到的說明都是固定的白話句子（`invalidArticleURLMessage`、`serviceBusyMessage` 等），技術原因只進紀錄 |
| 入口 | `submission_error_codes.go` | 提交請求被拒絕（HTTP 400）時的錯誤代碼。`SubmissionRequestErrorCode`（整數型別）與 15 個常數（2001–2041，依十位數分組：200x 本文、201x JSON 內容、202x 文章網址、203x `Idempotency-Key`、204x 事件；2041 只有 Go 會產生）、說明對照表 `submissionRequestErrorMeanings`、查說明的 `SubmissionRequestErrorMeaning`（查不到回「未知的錯誤代碼」，不會當機）。每個常數都明寫型別與整數字面值、不用 `iota`，測試要直接讀字面值比對共用檔。已發布的數值不能改，也不能換成別的意思。代碼表以 `photo-jobs` spec 的需求「Photo job submissions name the reason for a rejected request with an error code」為準，這裡不另抄一份 |
| 任務 | `job_service_client.go` | 任務服務客戶端，詳見下一節。`JobServiceClient` 介面、`LambdaJobServiceClient` 實作、六個操作的請求與回應解讀（`interpretResponse`）、兩種錯誤型別（`JobServiceRuleError`、`JobServiceCallFailure`）、`job_service_call` 紀錄（`logCall`）；任務文件的型別 `Job`、`JobResult` 也定義在這裡 |
| 任務 | `submission.go` | 提交流程。`Submitter` 的 `submit`（呼叫 `create` 並依 `next` 回應）、`answerCreateError`（`conflict` 轉 409）、`dispatchJob`（派送並依結果呼叫 `confirm_dispatch` 或 `reject_dispatch`）、`answerDispatchOutcome`、`busyFromJobServiceError`（任務服務出錯一律回 503 並記錄操作與原因）；`ParserReadiness` 介面、`isNilDependency`、25 秒整體上限 `defaultSubmissionTimeLimit` 與三句固定說明文字（`parserUnavailableMessage`、`resultTooLargeMessage`、`failedJobFallbackMessage`） |
| 任務 | `dispatch.go` | 背景派送。`BackgroundDispatcher` 介面、`LambdaDispatcher`（非同步 Invoke 自己，停用 SDK 重試）、`DispatchFailure`（`DispatchRejected` 與 `DispatchOutcomeUnknown` 兩種）、`WorkerEvent`、錯誤分類 `isExplicitLambdaRejection`／`isDefiniteRejectionStatus` |
| 擷取 | `worker.go` | 背景 worker。`Worker.Handle` 的順序是檢查事件、檢查解析器、`claimJob` 認領、解析、`publishResult` 寫回，詳見「背景 worker」。`PhotoParser` 介面、`Clock` 介面、`parseBeforeDeadline`／`extractionDeadline`（解析期限）、`classifyParseFailure`（失敗分類與固定說明）、`newClaimToken`、`logParseFailure`、`logResultTooLarge`、`normalizeJobResult` |
| 擷取 | `parser.go` | 解析器的設定與整體流程，以及讀文章與驗證照片共用的對外連線工具。`NaverPhotoParser`、`Parse`（依序讀文章、挑選、驗證、組結果）、`NewProductionPhotoParserFromEnv`／`loadProductionParserFromEnv`（依環境變數建立解析器，worker 暫時讀不到金鑰時用後者重讀）、`validatePhotoParserSettings`（金鑰、模型名稱 `modelNamePattern`、圖片主機）、設定錯誤分類 `setupCategory*`、核准主機清單 `approvedArticleHosts` 與 `approvedImageHosts`、受限制的 HTTP 用戶端（`newRestrictedHTTPClient`、`fetchBoundedResponse`、`isPublicAddress`，只連核准主機、最多重新導向 4 次、擋私有網路位址）、時間與大小上限常數（`parserMaxWindow`、`parserPublishReserve` 等） |
| 擷取 | `article.go` | 讀 Naver 文章頁。`readArticleCandidates` 先讀桌面版（含 `mainFrame`，`findMatchingMainFrame`），讀不到或找不到正文時改讀手機版；`postIdentity` 確認讀到的是同一篇文章，判斷（`articleIdentityFromURL`）直接呼叫 `http.go` 的 `postIdentityFromArticleURL`，和提交入口共用同一套規則：最終網址是四種單篇文章寫法（`/{blogId}/{logNo}`、`/PostView.naver`、`/PostView.nhn`、`/{blogId}?logNo=...`）之一、部落格 ID 與文章編號都相同，就算同一篇；只有內嵌的 `mainFrame` 例外，來源只接受 `/PostView.naver`，其他寫法不請求、改讀手機版；頁面上限 4 MiB（`articleHTMLMaxBytes`）；讀不到就回 `errArticleRead`，不呼叫模型 |
| 擷取 | `candidates.go` | 從文章 HTML 收集候選照片（`collectImageCandidates`，只收核准主機的 HTTPS 圖片，依出現順序編號、重複只留第一個），整理成交給模型的文字特徵（`formatCandidatesForModel`、`modelCandidate`）；`selectBySmartEditorRule` 是 SmartEditor 圖片規則；`maxImageCandidates`（200）是候選上限 |
| 擷取 | `selection.go` | 請模型挑照片。`selectPhotos` 決定走模型還是規則（候選超過 200 張不呼叫模型；模型失敗或回應無法使用時改用規則；解析期限已到不退回規則）；`selectionSystemPrompt`、`selectionOutputSchema`（structured outputs，只回 `photo_ids`）、`decodePhotoSelection`（核對編號都存在且不重複） |
| 擷取 | `verify.go` | 驗證選中的照片。`verifyPhotos` 同時最多驗證 4 張（`imageVerifyWorkers`），單張失敗只略過那一張；`fetchImageDimensions` 只讀檔頭（1 MiB，`imageHeaderMaxBytes`）確認格式（JPEG、PNG、GIF、WebP）與尺寸上限；`w3840Candidate` 嘗試改用 `w3840` 的高畫質版本 |
| 擷取 | `secret.go` | 讀 Anthropic 金鑰。`resolveAnthropicAPIKey`（設有 `ANTHROPIC_SECRET_ARN` 就只讀 secret，沒設才讀 `ANTHROPIC_API_KEY`，兩者不互相退路）、`readAnthropicAPIKey`、`isSecretInaccessibleError`（依 AWS 錯誤代碼分永久性與暫時性）、`secretReadTimeout`（5 秒）與重讀冷卻時間 `secretReadRetryCooldown`（30 秒）、固定錯誤文字 |
| 共用：紀錄 | `observability.go` | 結構化紀錄與模型用量。`newJSONLogger`、`ModelTokens`、`ModelCallRecord`、`ParseDiagnostics`、`logModelCall`、`logJobSummary`、`logParserUnavailable`、`httpAttemptCounter`（計算一次模型呼叫實際送出幾次 HTTP 請求）、挑選結果的差異張數 `countSelectionDifferences` |

### 任務服務客戶端

`JobServiceClient`（`job_service_client.go`）是提交入口與 worker 存取任務的**唯一**介面，每個操作一個方法，測試可以換成替身 `fakeJobService`。名稱沿用 Python 的 `JobServiceOperation`（見「命名規則」），任務服務請求的 `op` 欄位也是同一組字串。

| 方法 | 操作（請求的 `op`） | 呼叫方式 | 成功時回傳 |
| --- | --- | --- | --- |
| `Create(ctx, jobID, blogURL)` | `create` | 同步（`RequestResponse`） | `CreateResult`：`Created`、`Next`、`Job` |
| `ConfirmDispatch(ctx, jobID)` | `confirm_dispatch` | 同步 | `DispatchResult`：`Next`（只會是 `accepted` 或 `failed`）、`Job` |
| `RejectDispatch(ctx, jobID)` | `reject_dispatch` | 同步 | `DispatchResult` |
| `Claim(ctx, jobID, claimToken, requestID)` | `claim` | 同步 | 認領之後保存的 `Job` |
| `Complete(ctx, jobID, claimToken, result)` | `complete` | 非同步（`Event`） | 只有 `error`：成功代表事件已排進佇列，看不到任務服務有沒有寫入 |
| `Fail(ctx, jobID, claimToken, failure)` | `fail` | 非同步 | 同上；`JobFailure` 用 `FailureWithResult`（帶固定說明）或 `FailureTimedOut`（解析期限已到，逾時結果由任務服務寫入）建立，零值會被拒絕 |

- **同步呼叫**（`invokeSync`）：關閉 SDK 自己的重試（`aws.NopRetryer`，與派送一致），每次最多等 `jobServiceCallTimeout`（15 秒：任務服務自己逾時 10 秒，再留 5 秒給冷啟動）；呼叫端 context 剩餘時間更短時以它為準，所以提交裡每次呼叫的上限是「15 秒與整體 25 秒剩餘時間中較短的」。呼叫端 context 已結束時不送出呼叫。
- **非同步呼叫**（`invokeAsync`）：沿用 SDK 的預設重試，整個呼叫（含所有重試）同樣以 15 秒與呼叫端剩餘時間中較短的為上限，連線卡住時才不會一路等到 Lambda 逾時；Lambda 回 HTTP 202 才算成功，其他狀態碼是 `malformed_response`。
- **256 KiB 判斷**：`complete` 與 `fail` 的請求以實際送出的 JSON 計算大小（`maxAsyncRequestBytes`，`256 << 10`），超過就不送出、回傳分類 `request_too_large` 的 `JobServiceCallFailure`，剛好 256 KiB 仍送出。worker 看到它改送內容很小的 `fail`（`resultTooLargeMessage`）。
- **`claim` 結果不明時以同一個代號再呼叫一次**（在 `worker.go` 的 `claimJob`，不在客戶端）：被節流以外的呼叫失敗，任務服務可能已經寫入認領才逾時，同一個認領代號重送會得到相同結果；被節流時這次呼叫沒有執行，直接回錯誤讓 Lambda 重送事件。
- **錯誤只有兩種**，呼叫端用 `errors.As` 判斷：
  - `JobServiceRuleError`：任務服務確實處理過請求並依規則回答。帶 `Operation`、`Code`（`JobServiceErrorCode*`）、`Message`、`Retryable`，`conflict` 另帶 `Field`（`ConflictFieldParser`、`ConflictFieldBlogURL`），`not_processing` 另帶已保存的 `Status`。**Go 目前不看 `Retryable`**：提交入口對 `conflict` 以外的規則錯誤一律回 503，worker 的 `claim` 只認 `already_claimed`、`not_processing`、`not_found`、`expired` 四個代號，其他讓 Lambda 重送。
  - `JobServiceCallFailure`：呼叫本身失敗，不知道任務服務有沒有處理。`Kind`（`CallFailure*`）有 11 種：`throttled`、`function_error`、`timeout`、`canceled`、`connection_error`、`invoke_error`、`not_json_object`、`malformed_response`、`unknown_error_code`、`request_not_built`、`request_too_large`；來自 AWS 的錯誤另帶 `ErrorCode` 與 `HTTPStatus`。
  - **不認得的錯誤代號算呼叫失敗**（`unknown_error_code`），包括只有打包才會用到的 `not_ready`；回應只要有一處形狀不對（缺欄位、型別不對、`next` 或 `field` 不認得、任務 ID 與請求不同）也是 `malformed_response`，客戶端不猜測、不補預設值。兩種錯誤的文字只有操作與分類，不含回應內容、函式 ARN 或帳號 ID，也不保留底層錯誤（SDK 的錯誤文字可能含 ARN）。
- **`job_service_call` 紀錄**（`logCall`，每次呼叫剛好一筆）：欄位 `event`、`op`、`job_id`、`outcome`、`duration_ms`，以及呼叫失敗帶有 AWS 錯誤代碼或 HTTP 狀態碼時才有的 `error_code`（只收英數字、底線、句點、連字號且不超過 64 字元）與 `error_http_status`。`outcome` 是 `ok`（同步成功）、`queued`（非同步已排進佇列）、規則錯誤的代號，或呼叫失敗的分類（客戶端遇到沒有預期的錯誤型別時是 `unclassified`，出現就代表程式有誤）。等級：成功是 info、規則錯誤是 warn、呼叫失敗是 error。
- **新增或改動操作時**：Python 的 `JobServiceOperation`、`JobServiceErrorCode`、`JobSubmissionNext` 與 Go 的同名型別要一起改（Go 不會送出的操作，例如 `save_extraction_log`，不新增 Go 的常數）。`contracts/job/operations.json` 新增範例後，Go 要替每個範例二選一，否則 `TestJobServiceClientMatchesSharedExamples` 會失敗並列出範例名稱：
  - **Go 客戶端會送出的範例**：在 `job_service_client_test.go` 的 `sharedJobExampleExpectations` 補上預期結果。
  - **Go 客戶端不會送出的範例**（目前是一般任務的範例，也就是 `parser` 是 `regular`，以及 `save_extraction_log` 的範例，共八個）：把名稱加進同一個檔案的 `examplesNotSentByGoClient`，略過清單裡的範例不檢查，也不需要預期結果。
  - **略過清單的規則**：清單明確列出範例名稱，不依 `parser` 或 `op` 自動略過，所以之後真正需要 Go 處理的範例不會被悄悄漏掉；清單裡的名稱不是檔案裡的範例（範例被改名或刪除了）時，測試也會失敗並列出名稱，清單才不會留下過期的名稱；同一個範例不能同時有預期結果又在清單裡。

### 提交流程

提交入口只依任務服務回報的 `next` 與錯誤代號回應，不自己判斷受理、期限或寫入（完整回應碼表與錯誤訊息見 README 的「提交流程」）：

| 呼叫與結果 | 提交入口的回應 | `submit_rejected` 的 `reason`（有紀錄時） |
| --- | --- | --- |
| `create` 回 `next: dispatch` | 派送背景事件，再依下面「派送」三種結果處理 | 無 |
| `create` 回 `next: accepted` | 202 與原任務 ID，不派送 | 無 |
| `create` 回 `next: failed` | 500 與任務保存的第一則錯誤說明（`failedJobMessage`，沒有就用 `failedJobFallbackMessage`） | 無 |
| `create` 回 `conflict`，`field` 是 `parser` | 409「這次送出與先前的請求衝突，請重新送出一次。」 | `key_bound_to_other_job` |
| `create` 回 `conflict`，`field` 是 `blog_url` | 409「這次送出與先前另一篇文章的請求衝突，請重新送出一次。」 | `key_used_for_other_article` |
| `create` 回其他規則錯誤（例如 `unavailable`、`malformed`、`bad_request`） | 503 | `job_service_rule_error` |
| 任何一次呼叫被節流、函式錯誤、逾時、連線錯誤、回應形狀不對或代號不認得 | 503 | `job_service_call_failed` |
| 任何操作回的 `next` 不是它該有的值 | 503 | `job_service_unexpected_next` |

- 503 的紀錄都帶 `job_service_operation`（呼叫的操作）與 `job_service_outcome`（錯誤代號或失敗分類）兩個欄位。
- **25 秒整體上限**：`submit` 一開始就以 `submissionTimeLimit`（預設 `defaultSubmissionTimeLimit`，25 秒，短於 API Gateway 的 30 秒整合逾時）建立 context，派送與每一次任務服務呼叫都共用它；用完就回可重試的 503，Web 帶同一把 `Idempotency-Key` 重送。`create`、`confirm_dispatch`、`reject_dispatch` 對同一個請求重送都是安全的。測試用 `WithSubmissionTimeLimit` 縮短上限。
- 解析器尚未就緒（初始化設定有誤，或讀 secret 暫時失敗還沒恢復）時，提交入口在呼叫任務服務之前就回 503，不建立任務也不派送；就緒檢查（`ParserReady`）也會在冷卻時間過後順便觸發重讀 secret。

### 請求本文的檢查與錯誤代碼

`parseSubmissionRequest`（`http.go`）依固定的順序檢查，遇到第一個不合格的項目就回傳它的錯誤；事件版本不是 2.0 在 `Submitter.Handle` 最前面檢查，比本文的檢查更早。每個錯誤都帶著錯誤代碼，順序與每個代碼的意思以 `photo-jobs` spec 的需求「Photo job submissions name the reason for a rejected request with an error code」為準，**代碼表不在這裡另抄一份**；[`contracts/job/submission_request_errors.json`](../../contracts/job/submission_request_errors.json) 是同一張表加上一批「請求 → 代碼」案例，Go 與 Python 的測試都讀它（說明見 [`contracts/job/README.md`](../../contracts/job/README.md)）：Go 的結果和案例不同，就是 Go 要修；案例和 spec 不同時，以 spec 為準。

1. `readSubmissionBody`：本文大小（沒有本文、超過 16 KiB、base64 解不開，各有自己的代碼）；以 base64 送來的本文，編碼後與解碼後的大小都要檢查。
2. `readFirstJSONValue`：先把第一個 JSON 值**完整讀成** `json.RawMessage`，再看成員。
   - 讀取時的任何錯誤，包括只有空白的 `io.EOF` 與被截斷的 `io.ErrUnexpectedEOF`，都算「不是合法 JSON」。
   - 第一個值後面再讀一次必須剛好是 `io.EOF`，否則是「多餘資料」；`json.Decoder` 只略過空格、tab、換行與 CR 四種 JSON 空白。
   - 值裡任何字串（成員名稱也算）的 `\u` 跳脫，若是沒有配對的代理字元（例如只有 `\ud800`），算「無法以 UTF-8 表示的文字」。判斷交給標準庫 `jsontext` 的 `IsValid`（它和 `Token` 讀字串用同一套規則，不另外維護一份掃描程式）；`AllowDuplicateNames(true)` 讓重複的名稱不在這一步失敗，留給下一步分類。成對的跳脫（例如 `\ud83d\ude00`）不算，跳脫的反斜線後面剛好接文字 `ud800`（本文寫成 `\\ud800`）也不算。
3. `inspectSubmissionBody`：用新的 `json.Decoder` 的 `Token` 從頭走到尾，把問題記進 `submissionBodyFindings`，不是發現當下就回傳，所以問題出現在本文的哪個位置不影響結果。
   - 讀第一個 token 之前先呼叫 `UseNumber`，數字以原文讀入、不換成浮點數：沒有它，`1e400` 這類超出浮點數範圍的數字會讓 `Token` 回錯誤，被誤判成不是合法 JSON；開了之後數字的大小（`1e9999999999999999999`、任意長的整數）都不影響結果，只依它所在的位置分類。
   - 最外層必須是 JSON 物件；任何一層物件的成員名稱都不能重複（不論值是否相同；不同物件之間的同名成員不算重複）；最外層只能有一個名稱逐字是小寫 `blog_url` 的成員（`BLOG_URL` 這類只差在大小寫的也不行）；`blog_url` 的值必須是字串或 null（null 視同沒有帶）。
   - 只有讀到對應的 `}` 才算物件結束；`Token` 回傳的任何錯誤（包括 `io.EOF`）都算不是合法 JSON，不能當成「讀完了」。
4. `submissionBodyFindings.firstProblem`：全部走完之後，依固定順序挑第一個問題：重複的名稱、`blog_url` 以外的成員、`blog_url` 不是字串、沒有帶 `blog_url`（或值是 null）。這個順序和 Python 相同。
5. `NormalizeBlogURL`：`blog_url` 的字串不合格（包括空字串）是另一個代碼。沒有帶 `blog_url` 與網址不合格，回「請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：N）」；其他問題一律回「這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：N）」（`submissionRejectionMessage`），因為使用者換網址也沒有用。`N` 是這個問題的代碼，例如沒有帶 `blog_url` 是 2021、網址不合格是 2022、有 `blog_url` 以外的成員是 2015。
6. `uniqueHeaderValue` 與 `normalizeUUID`：`Idempotency-Key` 標頭（名稱不分大小寫）不是剛好一個，與剛好一個但值不是 UUID（含空值），各有自己的代碼。

`parseSubmissionRequest` 回傳的每個錯誤都帶著代碼（`*submissionRequestFormatError` 或 `*articleURLError`），呼叫端以 `submissionRequestErrorCodeOf` 取出，只有「已定義」的代碼才算取得。取不到代碼是程式錯誤：`Handle` 不猜測代碼，改回可重試的 503，並以 error 等級寫一筆 `reason` 是 `uncoded_rejection` 的 `submit_rejected` 紀錄，讓問題在紀錄裡浮現，而不是被當成請求有問題。新增或改動代碼時，Go 與 Python 兩邊的列舉、共用檔與 spec 一起改。

目前唯一不帶代碼的 400 在 `main.go`：`lambdaHandler.Handle` 收到的事件本身無法轉成 API Gateway 請求（只有直接呼叫函式才會發生，經 API Gateway 不會）時，不經 `Submitter`，直接回 `requestFormatMessage`，沒有代碼，也沒有 `submit_rejected` 紀錄；`main_test.go` 的 `TestLambdaHandlerDirectErrorsUsePlainLanguage` 就是以不帶代碼的說明斷言它。

### 文章網址規則

`NormalizeBlogURL`（`http.go`）把提交的 `blog_url` 正規化成 `https://blog.naver.com/{blogId}/{logNo}`，不合格就回傳錯誤，提交入口回 400「請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）」（代碼前的說明是 `invalidArticleURLMessage`，Python 的 `BLOG_URL_REJECTED_MESSAGE` 是同一句）。規則的唯一依據是 `photo-jobs` spec 的「Photo jobs accept only single Naver blog article URLs」；Web 的 `isValid`、Go 的 `NormalizeBlogURL` 與 Python 的 `blog_url.normalize_blog_url` 用同一份案例檔 `contracts/job/blog_urls.json` 測試（說明見 [`contracts/job/README.md`](../../contracts/job/README.md)），三邊對每個案例得到相同的判斷，兩個後端接受時也得到同一個正規網址。案例的預期值以 spec 為準：Go 的結果和案例不同，就是 Go 要修，不要改預期值。

`NormalizeBlogURL` 的順序：

1. 去掉前後空白（`strings.TrimSpace`，Unicode `White_Space`，U+001F 這類控制字元不算空白）；空字串或超過 2048 位元組就拒絕。
2. **`checkBlogURLSpelling`：`url.Parse` 之前的整串檢查**。`url.Parse` 會放過 Web 與 Python 不接受的寫法，所以先對去掉前後空白後的整串（含片段）做下面這些檢查，網址自己依規則切成主機、路徑、查詢與片段（主機是 `https://` 之後到第一個 `/`、`?` 或 `#` 之前，片段是第一個 `#` 之後，查詢是片段之前、第一個 `?` 之後，路徑是主機結束處到查詢或片段之前），不先交給 `url.Parse`：
   - 開頭必須是 `https://`（`httpsURLPrefix`）；只有 ASCII 的 `A`–`Z` 視同小寫（`lowercaseASCIILetters`，不用 `strings.ToLower`，它會把 Kelvin 符號 U+212A 這類非 ASCII 字元換成 ASCII 字母）
   - 逐個位元組檢查，不能有反斜線與控制字元（U+0000–U+001F、U+007F；U+0080–U+009F 不在其中）
   - 每個 `%` 後面都要接兩個十六進位數字（`isHexadecimalDigit`）
   - 主機必須完全等於 `desktopBlogHost` 或 `mobileBlogHost`（比對前同樣只用 `lowercaseASCIILetters` 轉小寫），所以帳號密碼、連接埠（含空的連接埠）、`%`、結尾的點都被擋下
   - 原始路徑不能有 `%2F` 或 `%5C`（大小寫都算）：路徑含非 ASCII 字元時，`url.Parse` 之後重新編碼的路徑已把 `%2F` 解成 `/`，後面的檢查看不出來
   - 查詢不能有 `;`
   - 路徑與查詢的每一段解碼後都必須是合法的 UTF-8（`decodesToValidUTF8`）：路徑 `+` 不變；查詢以 `&` 分段、略過空段、依第一個 `=` 分成名稱與值，`+` 先換成空白；即使那個參數之後不會被讀取也要檢查，所以 `?x=%FF` 整個網址不合格
3. 通過之後才交給 `url.Parse` 與原本的文章寫法判斷：HTTPS、主機、沒有帳號與連接埠，以及四種文章寫法 `/{blogId}/{logNo}`（結尾可以多一個 `/`）、`/PostView.naver` 與 `/PostView.nhn`（都要加 `blogId` 與 `logNo` 查詢）、`/{blogId}?logNo=...`；部落格 ID（`blogIDPattern`，最多 64 個字元）與文章編號（`postIDPattern`，1 到 20 位數字，不能全是 0）的格式。這一段的判斷與輸出的格式沒有改變，輸出的部落格 ID 用 `url.PathEscape`；改變的只有負責的程式：HTTPS、主機、帳號與連接埠仍由 `NormalizeBlogURL` 檢查，其餘「是哪一篇文章」（路徑不得含 `%2F`、`%5C` 或反斜線、四種寫法、部落格 ID 與文章編號的格式）改由共用函式 `postIdentityFromArticleURL` 負責，`NormalizeBlogURL` 與讀文章時比對最終網址的 `article.go`（`articleIdentityFromURL`）都呼叫它，兩邊對「哪些寫法算同一篇」的規則才不會各改各的。它不檢查主機，主機由呼叫端自己確認（讀文章時由 `validateFetchURL` 把關）。

套用共用規則之前，Go 會受理、現在回 400 的六種寫法（`TestSubmitRejectsSpellingsThatTheWebRejects`）：空的連接埠（`https://blog.naver.com:/user/12345`）、查詢裡的 `;`（`?a=1;b=2`）、解碼後不是 UTF-8 的查詢（`?x=%FF`）、查詢裡的反斜線、片段裡的控制字元（U+0000）、非 ASCII 部落格 ID 後的 `%2F`（`https://blog.naver.com/한글%2F12345`）。

### 背景 worker

`Worker.Handle` 的順序固定，所有任務讀寫都經任務服務：

1. 驗證事件類型、`job_id`（必須是小寫 UUID）與 Lambda request id（`lambdaRequestID`；缺少時回 `ErrLambdaRequestIDMissing`，不呼叫任務服務）。
2. **先檢查解析器，再認領**：解析器因暫時性錯誤（讀 secret 失敗，分類 `secret_read_failed`）不可用時，先在冷卻時間過後嘗試重讀，仍不可用就記錄分類、回傳錯誤讓 Lambda 重送，**不呼叫任務服務**，任務維持處理中。這一步一定排在認領之前：認領之後重送的事件會用新的認領代號，認領不到同一個任務。
3. **認領**（`claimJob`）：以新的隨機認領代號（`newClaimToken`，小寫 UUID v4）與 Lambda request id 呼叫 `claim`。`already_claimed`、`not_processing`、`not_found` 結束且不回錯誤；`expired` 記一筆狀態 `failed` 的 `job_summary` 後結束；呼叫失敗但不是被節流時，以同一個代號再呼叫一次（`isRepeatableClaimFailure`），仍失敗回錯誤；被節流或其他代號回錯誤，讓 Lambda 重送。
4. 解析器因永久性設定錯誤不可用（金鑰、模型、圖片主機設定有誤，secret 讀取被拒絕，secret 內容格式錯誤）：記錄設定錯誤分類，送 `fail`（`parserUnavailableMessage`），不解析。
5. 認領回來的 `blog_url` 不是 `NormalizeBlogURL` 的結果（只有資料被改壞時才會發生）：送 `fail`（`failedJobFallbackMessage`），不解析。
6. 解析（`parseBeforeDeadline`）：期限是任務 `expires_at`、Lambda 期限與解析器自己的視窗（`parserMaxWindow`，6 分鐘）三者最早的，再各扣掉 `parserPublishReserve`（20 秒）留給寫回；認領後已沒有時間就不呼叫解析器，也不會發出任何模型呼叫。
7. 寫回（`publishResult`），先寫模型呼叫紀錄再送：
   - 解析期限已到（`errExtractionDeadline`）：寫 `parse_failed`（分類 `extraction_deadline`），送 `fail` 加 `timed_out: true`，解析器隨期限回傳的結果一律捨棄，Go 不保留逾時說明的副本。
   - 解析失敗：寫 `parse_failed`，送 `fail`，結果只含 `classifyParseFailure` 選定的固定說明，不帶底層錯誤文字、網址或計數。
   - 解析成功：送 `complete`；請求超過 256 KiB（`request_too_large`）時改送 `fail`（`resultTooLargeMessage`）並寫 `result_too_large`。
8. **任務合計紀錄 `job_summary` 在送出成功之後才寫**，狀態是送出的狀態；送出失敗時回傳錯誤、不寫合計紀錄，Lambda 重送的事件會拿到 `already_claimed` 而結束，任務之後由期限收斂成逾時失敗。

被丟掉的付費結果（`complete` 送出成功，但任務服務因逾期或任務已被收斂而忽略）只看得到任務服務的日誌，見「紀錄事件」。

**Lambda 重送事件的次數與期限**：上面幾處「讓 Lambda 重送」靠的是 Lambda 對非同步事件的重試，模板 `infra/ai-parser.yaml` 以 `GoEventInvokeConfig` 明確設定（Go 1.0.12 起，change `set-event-invoke-config`）：worker 回傳錯誤（含逾時被停掉）時最多再重試 2 次（和 Lambda 的預設相同），被節流時在保留時間內一直重送；事件從排進佇列起最多保留 480 秒，等於任務期限（Python `apps/backend/src/jobs/service.py` 的 `SUBMISSION_LIFETIME_SECONDS`），待滿就丟棄並算進 Go 函式的 `AsyncEventsDropped`。事件在任務建立之後才派送，所以待滿 480 秒時任務一定已經逾期，丟掉不改變結果，任務由狀態查詢收斂成逾時失敗。改任務期限時要同步改這個設定，`infra/contract/aiparser/event_invoke_config_test.go` 會檢查兩者相等。

### 派送

`LambdaDispatcher.Dispatch` 用非同步 Invoke 呼叫目前這支函式自己（`invokedFunctionARN`，保留 alias），每次只呼叫一次、停用 SDK 重試。結果分三類，只看 SDK 的錯誤代碼與 HTTP 狀態碼，不看錯誤文字，無法分類一律當成「結果不明」：

| 結果 | 情況 | 提交入口的處理 |
| --- | --- | --- |
| 已確認 | Lambda 回 HTTP 202 | 呼叫 `confirm_dispatch`，依 `next` 回 202 或 500 |
| 結果不明 | 逾時、沒有回應、限流（429）、函式更新中（409）、服務端錯誤、無法分類的錯誤 | 不呼叫任務服務，任務維持處理中，回 503，並寫 `dispatch_failure`（`failure_kind` 是 `outcome_unknown`，warn） |
| 確定拒絕 | 權限不足、函式不存在、請求無效或過大（HTTP 400、403、404、413），或沒有 invoked ARN、用戶端未設定 | 呼叫 `reject_dispatch`，依 `next` 回 500 或 202，並寫 `dispatch_failure`（`failure_kind` 是 `rejected`，error） |

事件只帶 `_worker_type`（`agent_photo`）與 `job_id`，文章網址由 worker 認領時從任務服務取得，避免事件內容與任務不一致。

### 紀錄事件

提交入口、客戶端與 worker 都以 JSON 格式（`slog.NewJSONHandler`）把紀錄寫到標準輸出，每筆一行，用 `event` 欄位區分種類，任務相關的都帶 `job_id`。**紀錄只有數字與分類**，不含模型輸出文字、文章內容、照片網址、候選編號、金鑰、函式 ARN 或帳號 ID。紀錄在 Go 函式的日誌群組 `/aws/lambda/<stack 名稱>-go-photo-parser`（正式是 `prod-ai-parser-go-photo-parser`）；任務服務的紀錄在另一個日誌群組 `/aws/lambda/<stack 名稱>-python-jobs`。

| `event` | 時機與等級 | 主要欄位 | 來源 |
| --- | --- | --- | --- |
| `job_service_call` | 每次呼叫任務服務一筆：`ok`、`queued` 為 info，規則錯誤為 warn，呼叫失敗為 error | `op`、`job_id`、`outcome`、`duration_ms`，選用 `error_code`、`error_http_status` | `job_service_client.go` |
| `submit_rejected` | 提交入口沒有受理請求（400、404、405、409、503）：info 或 warn；`uncoded_rejection`（檢查請求時回了沒有已定義代碼的錯誤，是程式錯誤，回 503）是 error | `job_id`（已知才有）、`http_status`、`reason`，以及 `detail`（`invalid_request`）或 `job_service_operation`／`job_service_outcome`（任務服務相關的原因）；400 另外帶 `error_code`（JSON 整數）與 `error_meaning`，404、405、409、503 不帶 | `http.go` |
| `dispatch_failure` | 派送失敗：`rejected` 為 error，`outcome_unknown` 為 warn | `job_id`、`failure_kind`、`error_type`、`error_code`、`error_http_status`（有才輸出） | `submission.go` |
| `model_call` | 每次模型呼叫一筆（每篇文章最多一次）：成功 info，其他 warn | `job_id`、`call_number`、`http_attempts`、`outcome`、`http_status`、`api_error_type`、四種 token 數 | `observability.go` |
| `job_summary` | worker 的 `complete` 或 `fail` 送出成功後一筆，或 `claim` 回 `expired` 時（狀態 `failed`） | `job_id`、`terminal_status`、`photo_count`、`failed_photo_count`、`total_*` token 合計、`elapsed_seconds`、`selection_source`、`model_selected_count`、`rule_selected_count`、`model_only_count`、`rule_only_count` | `observability.go` |
| `parser_unavailable` | 解析器無法使用：暫時性（`secret_read_failed`）warn，永久性 error | `job_id`、`config_error` | `observability.go` |
| `parse_failed` | 解析失敗、任務即將改存為失敗：分類 `other` 為 error，其餘 warn | `job_id`、`failure_category`（`article_unreadable`、`no_body_photo`、`photos_unverifiable`、`model_unavailable`、`extraction_deadline`、`other`） | `worker.go` |
| `result_too_large` | `complete` 的請求超過 256 KiB、改送 `fail` 時：warn | `job_id`、`image_url_count`、`max_request_bytes` | `worker.go` |

用 CloudWatch Logs Insights 查（選對日誌群組）：

```text
# Go 的日誌群組：某個任務從頭到尾的紀錄（含每次呼叫任務服務的操作與往返時間）
fields @timestamp, event, op, outcome, duration_ms, reason, failure_kind, terminal_status
| filter job_id = "<job_id>"
| sort @timestamp asc

# Go 的日誌群組：部署後確認呼叫任務服務沒有持續失敗（權限還沒生效時會看到 error_code 是 AccessDeniedException）
fields op, outcome, error_code
| filter event = "job_service_call" and level = "ERROR"
| stats count() by op, outcome, error_code

# 任務服務的日誌群組：被丟掉的付費結果（status 是 completed 的 not_processing 是同一個認領代號重複送達，不算；
# parser = "ai" 排除一般任務：後端 2.5.0 起一般任務也經 complete 寫回，它們的同類紀錄另外看）
filter event = "job_result_ignored" and op = "complete" and parser = "ai" and (reason = "expired" or (reason = "not_processing" and status = "failed"))
| stats count()

# 任務服務的日誌群組：以函式錯誤結束、交給 Lambda 重試的 complete
filter event = "job_result_failed" and op = "complete"
| stats count()
```

`complete` 與 `fail` 是非同步呼叫，Go 這邊只記得到 `queued`。結果有沒有寫進任務，要看任務服務的 `job_result_ignored` 與 `job_result_failed`，以及它的 Lambda 指標 `Throttles`、`Errors`、`AsyncEventsDropped`；三個訊號的意義與日常檢查見 [`apps/backend/CLAUDE.md`](../backend/CLAUDE.md) 的「觀察被丟掉的付費結果」。

被丟掉的付費結果的查詢要帶 `parser = "ai"`：Python 的擷取 worker 改經任務服務之後（後端 2.5.0），一般任務也會送 `complete`，結果拖過期限時任務服務一樣印 `job_result_ignored`，但那不是付費結果。一般任務的同類紀錄不在這個查詢裡（change 04 讓提交改由任務服務接收之前，一般任務都由照片函式舊的 `create` 建立、沒有 `parser` 欄位，記成 `null`，這些舊任務最多 5 分鐘就結束，後端 3.0.5 起任務服務也不再接受沒有 `parser` 的任務，預期不會再出現；任務服務的提交建立的一般任務才記成 `regular`，所以 04 之前的紀錄不能用 `parser = "regular"` 篩選），另外看（拿掉 `parser = "ai"` 條件、以 `stats count() by parser` 分組即可）；量多代表一般任務的擷取常拖過期限。

### 環境變數

完整說明見 README 的「環境變數」，這裡只記開發時容易搞錯的地方：

| 名稱 | 誰讀 | 說明 |
| --- | --- | --- |
| `JOB_SERVICE_FUNCTION_NAME` | `main.go`（`jobServiceFunctionEnvName`） | 必要。任務服務函式的名稱或 ARN，部署的值是 ARN（模板匯入 `<環境>-JobServiceFunctionArn`）。缺少時初始化失敗：提交回 503、背景事件回錯誤。名稱與模板環境變數的一致性由 `infra_contract_test.go` 看守 |
| `ANTHROPIC_SECRET_ARN` | `secret.go` | 部署時必要。存放金鑰的 Secrets Manager secret ARN，模板只放 ARN，金鑰不放進函式設定 |
| `ANTHROPIC_MODEL` | `parser.go` | 必要。模型名稱，必須符合 `modelNamePattern`；模板直接寫成字面值 |
| `IMAGE_HOSTS` | `parser.go` | 必要。逗號分隔的圖片主機，只能從 `approvedImageHosts`（三個主機）挑選；模板直接寫成字面值，與打包服務函式共用同一份清單 |
| `ANTHROPIC_API_KEY` | `secret.go` | **僅供本機替身測試**。只有沒設 `ANTHROPIC_SECRET_ARN` 時才讀，部署的函式設定不會有它 |

## 部署

Go 有自己的版號與正式部署流程（Backend Go CD），與 Python、平台各自獨立；部署流程、略過規則、首次建立 `prod-ai-parser`、金鑰輪替與 AI 費用的緊急關閉，見 README 的「部署與發版」與 [`infra/README.md`](../../infra/README.md)。開發時要記得：

- **部署內容**是 `apps/backend-go/`（不含 `*_test.go`、`testdata` 與 `*.md`，它們不會進到執行檔）、`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json`，改了任何一個都要 bump `apps/backend-go/VERSION` 才會上線（沒 bump 時 Backend Go CD 只輸出 notice 略過）。
- **Go 改經任務服務分兩個 PR，必須依序合併**（細節、預覽變更清單的指令與回復方式見 [`infra/README.md`](../../infra/README.md) 的「Go 改經任務服務的部署順序（兩個 PR）」）。目前的狀態：兩個 PR 都已正式部署並確認。第一個 PR（Go 1.0.7）在 2026-12-16 確認；第二個 PR（Go 1.0.8）收回 S3 權限（Sid `ReadAndWriteJobObjects` 與 `CheckJobObjectExistence`）與 `S3_BUCKET_NAME`，在 2026-12-17 確認。第一個 PR 當時給 Go 角色呼叫任務服務的權限（Sid `InvokeJobService`）與環境變數 `JOB_SERVICE_FUNCTION_NAME`，並暫時保留 S3 權限與 `S3_BUCKET_NAME`；第二個 PR 要等第一個 PR 正式部署並確認、再過至少 6 分鐘（Go 函式逾時 360 秒）才合併。原因：同一次 stack 更新裡，函式的程式與角色的權限不保證同時生效，部署當下還在執行的舊 worker 會直接寫 `jobs/`。
- **回復的限制**（見 `infra/README.md` 的「回復的下限」）：兩個 PR 的回復順序不能反，先 revert 第二個 PR 再 revert 第一個（只 revert 第一個 PR 時，舊程式會在沒有 S3 權限的模板上讀寫 `jobs/` 而失敗）。目前的模板不能搭配早於 Go 1.0.7 的映像，那些映像直接讀寫 `jobs/`，沒有 S3 權限會失敗（推論，未實測）；要回到 1.0.7 以前，要取舊 tag 的模板，才會拿回 S3 權限。回到 1.0.7 或之後的 Go 映像，用目前的模板即可。另外，Go 1.0.7 起，**後端（Python）不能回復到 `backend-v2.3.2` 之前**：`backend-v2.3.0` 以前沒有任務服務的寫入操作，Go 的 AI 提交會全部回 503，非同步送出的 `complete`、`fail` 也會被默默丟掉；`backend-v2.3.1` 雖然有寫入操作，但不印 `job_result_failed`，`job_result_ignored` 在 `not_processing` 時也不帶 `status`，被丟掉的付費結果查不出來。
- **非同步呼叫設定**（Go 1.0.12，change `set-event-invoke-config`，#203）：`infra/ai-parser.yaml` 新增 `GoEventInvokeConfig`（設定見「背景 worker」最後一段），正式環境的變更清單預期是 `GoEventInvokeConfig` 為 Add、`GoFunction` 為 Modify（映像），沒有 `Replacement: True`。兩個 CloudFormation 執行角色要先能管理非同步呼叫設定，也就是帳戶基礎 stack 要先部署（第一個 PR #217 合併後在本機部署），順序與確認方式見 [`infra/README.md`](../../infra/README.md) 的「非同步呼叫設定的部署」。回復照「標準回復」revert 後 bump Go patch：設定沒有刪除政策，revert 部署後就從函式上移除，回到 Lambda 的預設（重試 2 次、事件最多保留 6 小時）。
- Go 要在後端 `backend-v2.3.2`（含六個寫入操作）之後才能上線，`prod-ai-parser` 也匯入 `prod-photo-resources` 的 `prod-JobServiceFunctionArn`，所以建立順序是 `photo-storage` → `photo-resources` → `ai-parser` → `api-gateway`。

## 測試

在 `apps/backend-go/` 執行，使用替身與本機伺服器，不需要真實的 Anthropic 金鑰或 AWS 帳號。任務規則本身（受理、期限、條件寫入競爭）由 Python 任務服務的測試涵蓋（`apps/backend/tests/test_job_service_writes.py` 與共用範例），Go 不重寫一份，只確認「依任務服務的結果回應或採取下一步」。測試上方的 `// spectra-scenario: <capability> / <Scenario>` 註解對應 `openspec/specs/` 的情境，新增測試時照既有寫法標註。

共用的替身與輔助都在 `helpers_test.go`：

- **`fakeJobService`**：任務服務替身，實作 `JobServiceClient`。測試以 `createReplies`、`confirmDispatchReplies`、`rejectDispatchReplies`、`claimReplies` 指定每個同步操作要回的結果（用 `createdReply`、`dispatchOutcomeReply`、`claimedReply` 與對應的 `*ErrorReply` 建立；第 N 次呼叫用第 N 個，超過數量時重複用最後一個），沒指定結果的同步操作被呼叫會讓測試失敗；`completeReplies` 與 `failReplies` 沒指定時視為排進佇列成功。替身用 `Calls`、`CallsOf`、`Operations` 記錄收到的每次呼叫（含 context 期限，用來驗證每次呼叫的時間上限）；`stubRuleError`、`stubConflictError`、`stubCallFailure` 建出兩種錯誤。
- **`workerHarness`**（`newWorkerHarness`）：把 worker、替身、解析器替身與擷取下來的紀錄（`capturedLogs`）接在一起；`makeWorkerContext` 帶 Lambda request id，`fixedClock` 與 `advancingClock` 固定或快轉時間。
- **提交與派送**：`fakeDispatcher`、`fakeLambdaInvoker`、`makeAPIGatewayRequest`、`stubParserReadiness`。
- **解析流程**：`parserRoundTripper`（假的 HTTP 傳輸，以網址指定回應）、`scriptedParserMessages` 與 `fakeAnthropicServer`（假的模型回應）、`newParserTestHarness`、各種文章 HTML 產生器。
- **共用任務案例**：`loadAIPhotoJobFixtures` 讀 `../../contracts/job/cases.json`，要求五個案例名稱都在。
- **共用文章網址案例**：`loadSharedBlogURLCases` 讀 `../../contracts/job/blog_urls.json`（`sharedBlogURLCase` 有 `Input`、`Normalized`、`Note`，`Normalized` 是 `nil` 代表該被拒絕），依檔案順序回傳；檔案讀不到、格式不對、沒有案例或 `input` 重複時讓測試失敗。
- **共用提交請求的錯誤代碼**：`loadSharedSubmissionRequestErrors` 讀 `../../contracts/job/submission_request_errors.json` 的 `codes` 與 `cases`；檔案讀不到、格式不對（含多餘的欄位或資料）、`codes` 或 `cases` 是空的、代碼的數值或名稱重複、案例的 `name` 空白或重複、案例的 `error_code` 不在 `codes` 裡時讓測試失敗。提交測試的輔助：`makeSubmissionRequestWithBody`（本文與標頭原樣放進請求，可以送出壞掉的本文）、`requireSubmissionRejection`（確認 400、帶代碼的說明、剛好一筆 `submit_rejected`、沒有呼叫任務服務也沒有派送）、`runSubmissionBodyCases`（逐列送出本文並確認代碼）。

| 測試檔 | 涵蓋 |
| --- | --- |
| `job_service_client_test.go` | 任務服務客戶端。`TestJobServiceClientMatchesSharedExamples` 讀 `../../contracts/job/operations.json`，逐一確認客戶端組出的請求等於範例的 `request`、範例的 `response` 解讀成 `sharedJobExampleExpectations` 以範例名稱為鍵的預期結果（沒有預期結果、也不在 `examplesNotSentByGoClient` 時失敗並列出名稱；一般任務與 `save_extraction_log` 的範例列在 `examplesNotSentByGoClient`，不檢查；`complete_bad_request` 這種客戶端不會送出的範例以「無法組出請求」確認）。另有同步與非同步的呼叫方式、錯誤分類（節流、函式錯誤、逾時、取消、連線）、回應不是 JSON 物件與形狀不對、不認得的代號、256 KiB 分界、`job_service_call` 紀錄、紀錄與錯誤不含敏感文字、建構函式驗證 |
| `submission_test.go` | 提交流程：「Submission outcomes」表逐列、重送（逾期未受理、已失敗、已受理、遺失回應後重送、未確認重新派送）、派送三種結果與 `confirm_dispatch`／`reject_dispatch` 的 `next`、25 秒整體上限與剩餘時間 |
| `main_test.go` | Lambda 入口與組裝：正式組裝的處理器把 worker 的解析器狀態接給提交入口（解析器設定失敗回 503 且不呼叫任務服務，就緒時回 202 並派送）；入口自己回的兩種錯誤（提交入口尚未設定回 503、事件無法解讀回 400）也用白話說明。這兩個測試原本在 `http_test.go`，原文搬過來 |
| `submission_error_codes_test.go` | 錯誤代碼常數：用 `go/parser` 讀 `submission_error_codes.go` 的整數字面值，和 `contracts/job/submission_request_errors.json` 的 `codes` 逐一比對名稱（去掉型別前綴、轉成大寫底線之後）、數值與說明，不多也不少，說明對照表的筆數也要相同；沒有定義的 2000 與 1001 查說明回「未知的錯誤代碼」且不會當機；名稱轉換的規則（`upperSnakeFromPascal`） |
| `http_test.go` | HTTP 層：解析器未設定回 503、路徑與 stage 前綴（含 stage 叫 `api` 時 `/api/photos/agent` 與 `/api/api/photos/agent` 都受理、`/photos/agent` 回 404）、方法不對的 405 帶 `Allow: POST`（受理的 202 與路徑不對的 404 不帶）、網址正規化與各種網址形狀（`TestNormalizeBlogURLMatchesSharedCases` 逐筆比對共用案例 `contracts/job/blog_urls.json`，接受的案例要回傳 `normalized`，`normalized` 是 `null` 的案例要回傳錯誤；`TestSubmitRejectsSpellingsThatTheWebRejects` 確認六種原本 Go 會受理的寫法經提交入口回 400、不呼叫任務服務、不派送）、無效請求與過大本文、本文成員與錯誤代碼（重複或大小寫不同的 `blog_url`、本文寫到一半就結束、任意大小的數字依位置分類、落單代理字元的跳脫、`null` 的 `blog_url`、最外層或 `blog_url` 的型別不對，每一列都確認 400 的代碼訊息、`submit_rejected` 的 `error_code` 與 `error_meaning`、沒有呼叫任務服務也沒有派送；`TestSubmitAgreesWithSharedSubmissionRequestCases` 把共用檔 `submission_request_errors.json` 的 `cases` 逐筆送進提交入口；`TestSubmissionRequestErrorCodeOfRequiresADefinedCode` 確認只有已定義的代碼才算取得）、錯誤說明用白話（400 帶代碼，其他狀態碼的紀錄不帶 `error_code`） |
| `dispatch_test.go` | 派送分類（限流與函式更新衝突為結果不明、403 為確定拒絕、非 202 狀態碼）、不重試、紀錄只記錯誤分類 |
| `worker_claim_test.go` | worker：認領（新代號、request id、重複事件只進一次解析器）、結果不明時以同一代號重呼叫、不重呼叫被節流的認領、依規則錯誤結束或失敗、寫回失敗時回錯誤且不寫合計紀錄、256 KiB 分界、`blog_url` 被改壞、解析器暫時與永久不可用、解析期限（任務期限減預留時間）、固定說明與失敗分類 |
| `job_state_test.go` | worker 寫回的基本情境：期限內成功送 `complete`（帶認領代號與保序的結果）、已完成的任務重送時不重新解析、解析失敗送 `fail` |
| `observability_test.go` | 模型呼叫結果分類與用量、挑選差異張數、各紀錄的欄位名稱與等級、缺少 logger 時不當機、HTTP 請求次數計算、不含敏感內容 |
| `parser_test.go` | 解析器設定驗證與錯誤分類、解析期限 context、三個核准圖片主機、worker 保留 nil 解析器 |
| `secret_test.go` | 金鑰讀取：secret 的 JSON 欄位、內容格式錯誤、依 AWS 錯誤代碼分暫時與永久、優先使用 secret 而不退回環境變數、冷卻後重讀 |
| `article_test.go` | 讀文章：沒有 SmartEditor 正文、讀不到文章時不呼叫模型、桌面版對不上時改讀手機版、文章網址屬於另一篇；桌面版轉址到同一篇的另一種寫法（`PostView.nhn`、帶 `Redirect=Log` 與 `logNo` 的 `/{blogId}`、`PostView.naver`）照常讀並發布照片，轉到別篇（文章編號或部落格不同）則失敗、不讀手機版、不呼叫模型；桌面版的 `mainFrame` 指向別篇、手機版轉址到同一篇的 `PostView.nhn` 時，從手機版發布照片；`mainFrame` 只認 `/PostView.naver`（指向同一篇的 `PostView.nhn` 時不請求，改讀手機版）；直接呼叫 `articleIdentityFromURL` 的表格（四種寫法的同一篇與不同篇、路徑含 `%2F` 或 `%5C`、重複的 `logNo`、沒有 `logNo` 的部落格首頁） |
| `candidates_test.go` | 候選照片收集（正文區、整頁、核准主機與 HTTPS、延遲載入來源、重複引用、超過 200 張）與交給模型的文字特徵 |
| `selection_test.go` | 模型挑選與規則退路：依文章順序發布、模型失敗或回應無法使用時改用規則、空答案的交叉核對、候選過多不呼叫模型、請求內容 |
| `verify_test.go` | 照片驗證：導向未核准主機、單張失敗略過與編號、全部失敗、解析期限、WebP、升級 `w3840` 與去重 |
| `infra_contract_test.go` | 只核對 Go 常數與模板字面值一致（逐行解析，不依賴 `infra/contract`）：AI 路由路徑與呼叫權限、AI 路由沒有開關、模型名稱規則、`ANTHROPIC_SECRET_ARN` 與沒有 `ANTHROPIC_API_KEY`、`JOB_SERVICE_FUNCTION_NAME` 的名稱與模板匯入任務服務 ARN 的環境變數一致、`IMAGE_HOSTS` 等於核准清單。模板本身的結構檢查（Go 角色的權限範圍、export 名稱、刪除政策等）在 `infra/contract/aiparser`，也由 Backend Go CI 執行 |

## 開發慣例

- 開發在 devcontainer 內進行；在 `apps/backend-go/` 執行，三個都必須通過：

  ```bash
  gofmt -l .               # 必須沒有任何輸出
  go vet ./...
  go test -race -count=1 ./...
  ```

  改了模板、參數檔或任務服務的共用範例時，另外在 `infra/contract` 執行 `go test -race -count=1 ./...`，並在 devcontainer 內對 `infra/ai-parser.yaml` 跑 `cfn-lint`。
- 版號在 `apps/backend-go/VERSION`（純文字，一行 X.Y.Z）。改了部署內容（範圍見「部署」）就要 bump 才會上線：新功能或對使用者可見的行為變更 bump minor，bug 修正與開發者工具 bump patch，規則見根目錄 [CLAUDE.md](../../CLAUDE.md)。只改測試（`*_test.go`、`testdata`）或文件（`*.md`）不算部署內容，不必 bump。
- 註解與紀錄訊息用白話正體中文：每個識別字（常數、變數、struct 欄位、interface 方法、函式）各自一則註解，不要合寫在一起；說明的對象是不熟悉程式的人。使用者會看到的錯誤說明一律是固定的白話句子，不帶入底層錯誤文字、網址、金鑰或回應內容，技術原因只寫進結構化紀錄。
- 紀錄只放數字與分類；新增紀錄事件時，事件名稱與欄位名稱用英文 snake_case，並同步更新 README 與本檔的「紀錄事件」。
- 新增或改動的對外連線，都要走 `parser.go` 的受限制 HTTP 用戶端（只連核准主機），不要另外建 `http.Client`。

### 命名規則

型別、常數、變數、欄位與函式的名稱**不縮寫**：不用 `Op`、`Req`、`Resp`、`Cfg` 這類，改用完整單字（例如 `Operation`、`Request`、`Response`、`Config`）；Go 慣例的哨兵錯誤 `ErrXxx` 可以保留。同一個概念在 Python 已經有名稱時，沿用同一個名稱，兩邊對照閱讀與搜尋才找得到同一個詞：任務服務的操作名稱、錯誤代號與下一步，Go 的 `JobServiceOperation`、`JobServiceErrorCode`、`JobSubmissionNext` 對應 `apps/backend/src/data_models.py` 的同名型別；常數以完整的型別名稱為前綴，例如 `JobServiceOperationCreate`、`JobServiceErrorCodeNotFound`、`JobSubmissionNextDispatch`。Python 沒有對應名稱的概念（例如呼叫失敗的分類 `CallFailureKind`）也用完整單字。新增或改名時，Python 與 Go 兩邊一起改。任務服務請求的 `op` 欄位是既有的介面名稱，不受這條規則影響（Go 紀錄的 `op` 欄位也是同一個名稱）。寫法和 [README.md](README.md) 的「工具鏈與本機驗證」、[`apps/backend/CLAUDE.md`](../backend/CLAUDE.md) 的「開發慣例」一致。
