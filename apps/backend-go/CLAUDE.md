# Backend Go 開發指引

> 共用規範（註解、版號、Spectra、Dev Container）見根目錄 [AGENTS.md](../../AGENTS.md)。
> 行為的完整說明（提交流程、回應碼、背景 worker、紀錄事件與查詢、環境變數、發版）見 [README.md](README.md)；部署程序、上線順序與回復的下限見 [infra/README.md](../../infra/README.md)。行為的規格以 `openspec/specs/` 為準：任務與提交看 `photo-jobs`，AI 解析看 `backend-ai-photo-parser`。

## 架構上不能改變的事

- **一支 Lambda 兩個角色**：事件沒有 `_worker_type` 就是 `POST /api/photos/agent` 的提交（`http.go`、`submission.go`），有就是背景 worker（`worker.go`）；入口與組裝在 `main.go`。所有程式都在同一個 `main` 套件，沒有子套件。
- **任務只經任務服務**：Go 沒有 S3 用戶端，也沒有 S3 權限。任務的建立、認領、派送紀錄與結果寫回，都呼叫 Python 任務服務函式（`<stack 名稱>-python-jobs`）的六個操作，介面是 `job_service_client.go` 的 `JobServiceClient`。受理、期限、條件寫入與競爭時重讀只在任務服務實作；Go 只依它回的 `next` 與錯誤代號回應或採取下一步，不自己判斷，也不要加回 S3 存取。
- **任務服務的錯誤只有兩種**：`JobServiceRuleError` 是任務服務依規則回答，`JobServiceCallFailure` 是呼叫本身失敗、不知道有沒有處理。不認得的代號與形狀不對的回應都算呼叫失敗，客戶端不猜、不補預設值；唯一的例外是 `conflict` 的 `field`：不認得的字串原樣保留，提交入口回 409 與通用說明，因為同一把 key 重送不會成功，不能回可重試的 503。Go 目前不看 `Retryable`：提交入口對 `conflict` 以外的規則錯誤一律回 503，worker 的 `claim` 只認 `already_claimed`、`not_processing`、`not_found`、`expired`。
- **worker 的順序各有理由，不要調換**：
  - 先檢查解析器再認領：認領之後重送的事件會用新的認領代號，認領不到同一個任務。
  - `claim` 結果不明、但不是被節流時，用同一個認領代號再呼叫一次：任務服務可能已經寫入才逾時。
  - `job_summary` 在 `complete` 或 `fail` 送出成功之後才寫。
- **派送失敗只看 SDK 的錯誤代碼與 HTTP 狀態碼**，不看錯誤文字；無法分類一律算「結果不明」（任務維持處理中、回 503）。只有第一次提交（`create` 回 `created` 是 true）確定被拒絕才呼叫 `reject_dispatch`；重送時確定被拒絕比照結果不明，因為先前的派送可能已經送達。
- **提交有 25 秒的整體上限**（短於 API Gateway 的 30 秒），派送與每次任務服務呼叫共用它；`create`、`confirm_dispatch`、`reject_dispatch` 用同一把 `Idempotency-Key` 重送都要維持安全。
- **提交入口回的每個 400 都帶錯誤代碼**（經 `rejectInvalidRequest`）。取不到已定義的代碼是程式錯誤：回 503 並記 `uncoded_rejection`，不猜代碼。已發布的代碼數值不能改，也不能換成別的意思。

## 已知的取捨

- **並行重送時，第一次提交被確定拒絕可能把已排隊的任務標成失敗**：要同一把 `Idempotency-Key` 的兩個請求同時進行（例如斷線後自動重送），重送的派送成功，第一次的派送又剛好遇到權限或函式變更。窗口只到重送寫入 `confirm_dispatch` 或 worker 認領為止，之後 `reject_dispatch` 只會回已受理。後果是使用者要重新提交一次；worker 認領不到失敗的任務，不會呼叫模型，也不會產生費用，所以接受。一般任務（Python）接受同一個取捨。

## 要一起改的地方

- **任務服務的操作、錯誤代號或 `next`**：Python `apps/backend/src/data_models.py` 的 `JobServiceOperation`、`JobServiceErrorCode`、`JobSubmissionNext`，與 Go 的同名型別一起改。Go 不會送出的操作（例如 `save_extraction_log`）不加 Go 的常數。
- **`contracts/job/operations.json` 新增範例**：Go 要二選一，否則 `TestJobServiceClientMatchesSharedExamples` 會失敗並列出名稱：
  - 在 `job_service_client_test.go` 的 `sharedJobExampleExpectations` 補上預期結果；
  - 或確定 Go 不會送出它，把名稱加進 `examplesNotSentByGoClient`。這份清單逐一列名稱，不依 `parser` 或 `op` 自動略過。
- **文章網址規則與提交請求的錯誤代碼**：依據是 `photo-jobs` spec，共用案例在 `contracts/job/blog_urls.json`（Web、Python、Go 都讀）與 `contracts/job/submission_request_errors.json`（Python、Go 都讀）。Go 的結果和案例不同就修 Go；案例和 spec 不同時以 spec 為準。不要為了讓測試通過而改預期值。新增代碼時 spec、共用檔、Python 與 Go 的列舉一起改；Go 的常數明寫型別與整數字面值、不用 `iota`，因為 `submission_error_codes_test.go` 用 `go/parser` 讀字面值比對。
- **「哪些寫法算同一篇文章」只由 `postIdentityFromArticleURL` 判斷**：提交（`NormalizeBlogURL`）與讀文章（`article.go`）共用它，不要各寫一份。
- **任務期限**：Python `apps/backend/src/jobs/service.py` 的 `SUBMISSION_LIFETIME_SECONDS`（480 秒）要等於 `infra/ai-parser.yaml` 裡 `GoEventInvokeConfig` 的事件保留時間，由 `infra/contract/aiparser/event_invoke_config_test.go` 看守。
- **Go 常數與模板字面值**（AI 路由路徑、模型名稱規則、`JOB_SERVICE_FUNCTION_NAME`、`IMAGE_HOSTS` 的核准清單）由 `infra_contract_test.go` 核對；模板本身的結構（角色權限範圍、export、刪除政策）在 `infra/contract/aiparser`。分工見 README 的「測試範圍與 `infra/contract` 的分工」。
- **新增紀錄事件或欄位**：名稱用英文 snake_case，並更新 README「結構化紀錄與用量」的事件表。

## 安全與隱私

- **連 Naver（文章與圖片主機）一律走 `parser.go` 的 `newRestrictedHTTPClient` 與 `fetchBoundedResponse`**：只連核准主機、每次重新導向都重新檢查、擋非公開網路位址、讀取有大小上限。不要另外建 `http.Client` 去連 Naver。模型 API 的用戶端（`newAnthropicMessages`）是唯一的例外，它不跟隨重新導向。
- **紀錄只放數字與分類**：不含模型輸出、文章內容、照片網址、候選編號、金鑰、函式 ARN 或帳號 ID。錯誤型別的文字也不保留 SDK 的底層錯誤，因為它可能含 ARN。
- **使用者看到的說明一律是固定的白話句子**：不帶底層錯誤、網址或回應內容，技術原因只寫進結構化紀錄。
- **金鑰**：設了 `ANTHROPIC_SECRET_ARN` 就只讀 secret，不退回 `ANTHROPIC_API_KEY`。後者只供本機替身測試，部署的函式設定不會有它。

## 驗證

在 Dev Container 內的 `apps/backend-go/` 執行，三個都要通過：

```bash
gofmt -l .               # 必須沒有任何輸出
go vet ./...
go test -race -count=1 ./...
```

- 改了 `infra/ai-parser.yaml` 或 `infra/params/*-ai-parser.json`：另外在 `infra/contract` 執行 `go test -race -count=1 ./...`。cfn-lint 不在 Dev Container 裡，要在主機的 repo 根目錄執行 `uvx cfn-lint@<版號> infra/ai-parser.yaml`，版號寫在 `.github/actions/setup-cfn-lint/action.yml`。
- 改了 `contracts/job/` 的共用檔：上面的 `go test` 會讀它們；Python 與 Web 的測試也讀，要一起跑。
- 部署內容是 `apps/backend-go/`（不含 `*_test.go`、`testdata` 與 `*.md`）、`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json`，改了要 bump `apps/backend-go/VERSION`。

## 測試慣例

- 測試用替身與本機伺服器，不需要真實的 Anthropic 金鑰或 AWS 帳號。共用的替身與輔助都在 `helpers_test.go`（任務服務替身 `fakeJobService`、`workerHarness`、假的 HTTP 傳輸與模型伺服器、共用案例的讀取函式），寫新測試前先找現成的。
- 任務規則本身（受理、期限、條件寫入競爭）由 Python 任務服務的測試涵蓋，Go 不重寫一份，只確認「依任務服務的結果回應或採取下一步」。

## 命名

型別、常數、變數、欄位與函式的名稱不縮寫：不用 `Op`、`Req`、`Resp`、`Cfg`，Go 慣例的哨兵錯誤 `ErrXxx` 可以保留。Python 已經有名稱的概念沿用同一個名稱，常數以完整的型別名稱為前綴（例如 `JobServiceOperationCreate`）。任務服務請求與紀錄裡的 `op` 欄位是既有的介面名稱，保留。
