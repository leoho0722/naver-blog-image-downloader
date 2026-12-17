## Context

路由切換 C（#69）分成六個依序上線的 change，這是第二個。01（`01-share-job-submission-rules`）讓三邊共用單篇文章網址規則，Python 有 `blog_url.normalize_blog_url`。這個 change 讓任務服務具備一般任務需要的三件事，但還沒有呼叫者：

1. `create` 與 `claim` 接受一般任務。
2. 保存擷取 log 的操作。
3. 提交入口 `POST /api/photos`，並能觸發擷取 worker。

**現況**（`backend-v2.3.2` 起，2026-12-17 盤點）：

- **寫入操作**：任務服務有八個操作。`jobs/api.py` 的 `_create` 與 `_claim` 只接受 `parser == "ai"`（常數 `_AI_PARSER`），`jobs.service.create_submission` 與 `claim` 以 `job.get("parser") != parser` 比對保存的任務。
- **一般任務**：由照片函式以舊的 `jobs.service.create` 建立，沒有 `parser`，期限 300 秒。擷取 worker 以 `get_processing`、`complete`、`fail`、`save_extraction_log` 直接讀寫 S3。
- **任務服務的限制**：
  - 角色只有 `jobs/*` 讀寫與 `ListBucket`，沒有 `lambda:InvokeFunction`，由合約測試 `TestJobServiceRoleCannotInvokeAnyFunction` 看守。
  - 環境變數只有 `S3_BUCKET_NAME` 與 `DEBUG_MODE`。
  - 執行上限 10 秒。
- **模板裡函式互相引用的寫法**：照片函式與打包服務都以「名稱組出的 ARN」互相授權，不用 `GetAtt`，避免互相依賴（見 `infra/photo-resources.yaml` 的 `LambdaPackagerInvoke`、`LambdaJobServiceInvoke` 註解）。
- **Go 的提交入口**（`apps/backend-go/http.go`、`submission.go`、`dispatch.go`）是這次要比照的對象：
  - 請求規則：本文 16 KiB、只有 `blog_url`、網址檢查排在 `Idempotency-Key` 之前。
  - 回應：202、409、500、503。
  - 派送：分三類，事件只帶 `job_id`。
  - 紀錄：`submit_rejected`、`dispatch_failure`。

已封存的 `openspec/changes/archive/2026-12-16-01-add-job-service-write-operations/design.md`，在決策「#69 的一般任務怎麼沿用這些操作」裡已經定好幾件事：

- 一般任務沿用這六個操作。
- 提交入口不呼叫 `confirm_dispatch`。
- 擷取 worker 用 `claim`、非同步的 `complete`／`fail`，計時到期用 `fail` 的 `timed_out`。

同一份設計也列出 #69 要另外處理的五件事，本 change 處理其中三件：

- 第 1 件：擷取 log 要有保存的操作。
- 第 2 件：任務服務要能呼叫擷取 worker。
- 第 3 件：HTTP 提交路由要經 `jobs/api.py` 的同一段檢查。

## Goals / Non-Goals

**Goals:**

- 任務服務能建立、認領一般任務，並替認領的 worker 保存擷取 log。
- 任務服務的 `POST /api/photos` 與 Go 的 `POST /api/photos/agent` 對同一種請求回同一種狀態碼與訊息，舊頁面送 `action` 時請使用者重新整理。
- 任務服務只能以非同步方式呼叫同一個 stack 的照片函式，模板寫法讓 03 加上反方向的呼叫時不會互相依賴。
- 上線後對使用者沒有任何差異。

**Non-Goals:**

- **擷取 worker 改用任務服務**：擷取 worker 改用 `claim` 等操作，屬於 `03-move-extraction-worker-to-job-service`。
- **照片函式把提交轉給任務服務**：移除 `action`、照片函式把請求轉給任務服務，屬於 `04-forward-photo-submissions-to-job-service`。
- **API Gateway 改接任務服務**：屬於 `05-point-photo-route-at-job-service`。
- **收回照片函式的權限、刪除舊函式**：舊的 `jobs.service` 函式在 03、04 刪除，`packager.client` 在 04 刪除，照片函式的 S3 權限在 `06-retire-photo-function-routes` 收回。
- **節流與拆分**：給 `POST /api/photos` 加節流，或把任務服務拆成只收內部呼叫的函式，沿用 #70 的做法，等三個觀察訊號出現時再評估。
- **共用請求案例檔**：見決策「任務服務的提交入口比照 Go 的請求規則，但不共用請求案例檔」。

## Decisions

### 一般任務沿用 create 與 claim，parser 加上 "regular"

`jobs/api.py` 的 `_create` 與 `_claim` 改成接受 `"ai"` 與 `"regular"` 兩個值，其他值（含大小寫不同）照舊回 `bad_request`。

- **保存與期限**：
  - `create` 保存請求的 `parser`，期限沿用 `SUBMISSION_LIFETIME_SECONDS`（480 秒）。擁有者 2026-12-17 決定兩種任務一律 8 分鐘。
  - 逾時訊息由既有的 `timeout_result` 依 `parser` 決定：不是 `"ai"` 就是「照片擷取逾時，請重新提交文章。」。
- **沒有 `parser` 的舊任務**：`create_submission` 的重送比對與 `claim` 的比對，都把沒有 `parser` 欄位的任務當成 `"regular"`。
  - 03 部署的當下，照片函式舊程式建立的任務（沒有 `parser`、期限 300 秒）可能已經排進佇列；新的擷取 worker 以 `parser: "regular"` 認領時，這樣才不會被當成 `conflict` 而卡到逾時。
  - AI 任務一定有 `parser: "ai"`，不受影響。
- **理由**：沿用已封存的 01 決策，不另開一組操作；`parser` 是既有欄位，讀它的地方（`is_ai`、`timeout_result`、打包的訊息）都以 `== "ai"` 判斷，多一個值不影響它們。
- **替代方案**：一般任務不存 `parser`，維持舊任務的形狀。不採用，因為 `create` 的重送比對需要一個明確的值，空值會讓「沒帶 parser 的請求」與「一般任務」混在一起。

### 擷取 log 由任務服務代存，新增 save_extraction_log

新操作 `{"op": "save_extraction_log", "job_id", "claim_token", "logs"}`，同步呼叫。

- **檢查**：任務不存在回 `not_found`；`worker_claim_token` 不是這個代號回 `claim_mismatch`。
- **寫入**：其餘把 `{"job_id", "logs"}` 寫到 `jobs/{job_id}/{job_id}_logs.json`，覆蓋舊的 log，回 `{"ok": true}`。
- **不看的東西**：不看任務狀態與期限，因為 worker 在送出結果、甚至逾時處理之後才保存 log。不改任務文件。
- **實作**：沿用 `jobs.repository.write_extraction_log`，不必條件寫入，因為只有認領的 worker 會寫這個物件。
- **理由**：
  - 擷取 log 屬於任務，位置不變。這和 `move-package-logs-to-packages` 的 Non-Goal「擷取 log 屬於任務，放在 jobs/ 是對的」一致。
  - 由任務服務代存，擷取 worker 之後就不需要任何 S3 權限（擁有者 2026-12-17 選定）。
  - 檢查認領代號，可以擋住 Lambda 重送的事件，或別的 worker 把 log 蓋掉。
- **替代方案**：
  - 把 log 搬到 `logs/` 之類的新前綴、給照片函式只寫那裡的權限。不採用，因為會多一種存放位置與生命週期規則，照片函式也仍然需要 S3 權限。
  - 改成只寫 CloudWatch。不採用，因為 log 檔是除錯時直接拿 `job_id` 找的資料。

### 任務服務的提交入口比照 Go 的請求規則，但不共用請求案例檔

`routes/jobs.py` 的 `_ROUTES` 加上 `"POST /api/photos"`。

- **檢查順序比照 Go**：本文 → 網址 → `Idempotency-Key`，錯誤訊息也用 Go 的同一組字串。
- **本文檢查**：沿用照片函式的 `request_body.read_request_body`，再加上：
  - 16384 位元組上限。
  - 只能有 `blog_url`。
  - `blog_url` 不是字串也不是 `null` 時回格式錯誤。Go 解碼到字串欄位會失敗，所以也是格式錯誤。
- **建立與派送的流程放在 `jobs/submission.py`，路由只做請求檢查與回應**：
  - 新增 `submit_regular_job(job_id, blog_url) -> RegularJobSubmission`，依序以 `jobs.api.handle_request` 在同一個行程呼叫 `create`、`next` 是 `dispatch` 時以 `workers.invoke_async_by_name` 派送、確定拒絕時呼叫 `reject_dispatch`。
  - 經 `jobs.api` 呼叫 `create`，才會經過 `jobs/api.py` 的欄位檢查，不會繞過（封存的 01 design 列的第 3 件事）；Go 也經同一段檢查，所以檢查只有一份。`jobs.api` 不得匯入 `jobs.submission`，由邊界測試看守，避免循環。
  - 回傳具型別的結果：`outcome` 是 `accepted`、`failed`、`conflict` 或 `busy`，另帶回應與紀錄需要的欄位（任務、失敗說明、衝突欄位、出錯的操作與分類、派送失敗的錯誤資訊）。
  - `routes/jobs.py` 的處理函式只檢查請求、呼叫它，再把結果轉成 HTTP 回應與 `submit_rejected`、`dispatch_failure` 紀錄。
  - **理由**：路由層只負責請求解析與 HTTP 回應（`apps/backend/CLAUDE.md` 的分層）；打包的對應流程也在規則層（`packager.service.request_package`）。之後若有第二個入口要建立一般任務（例如重新派送），可以直接重用。
- **回應**：依 `next` 與錯誤代號回應：
  - `failed` 的訊息先取 `result.errors` 的第一則。
  - 沒有時取一般任務舊形狀的 `result.error`，例如 worker 拋例外時存的 `{"error": ...}`。
  - 再沒有就用「照片擷取失敗，請稍後再重新提交。」。
- **不共用請求案例檔**：
  - Go 的 `encoding/json` 比對欄位名稱不分大小寫（`{"BLOG_URL": ...}` 會被當成 `blog_url`），也會解開 `isBase64Encoded` 的本文。
  - Python 若要通過同一份案例，就得照抄這兩種寬鬆行為，但 Web 只送小寫的 `{"blog_url"}` 文字本文，照抄對使用者沒有好處。
  - 所以兩邊各自依 spec 的範例表測試。spec 寫明 Python 拒絕 base64 本文；欄位名稱大小寫不同的寫法只有直接呼叫 API 的人會送，兩邊結果不同（Go 接受、Python 回格式錯誤）也不影響 Web。
- **替代方案**：
  - 共用 `contracts/job/submission_requests.json`。不採用，理由如上。
  - 在 `jobs/api.py` 加一個 HTTP 專用的操作。不採用，因為內部 API 不碰 HTTP（`apps/backend/CLAUDE.md` 的「模組依賴方向」）。
  - 把建立、派送、拒絕的流程寫在 `routes/jobs.py` 的處理函式裡。不採用，理由見上。

### 派送擷取 worker：事件只帶 job_id，不呼叫 confirm_dispatch

**呼叫失敗的共用分類**（02 定下，03 的 `jobs.client` 與 04 的轉送沿用，不靠例外訊息判斷）：`workers.py` 新增 `ServiceCallFailure(Exception)`，帶 `kind`、`error_code`、`error_http_status`。`kind` 是 `data_models.CallFailureKind`，名稱與值比照 Go 的 `CallFailureKind`：

| `kind` | 情況 |
| --- | --- |
| `throttled` | Lambda 因並行名額不足拒絕（`TooManyRequestsException`，HTTP 429） |
| `function_error` | 同步呼叫的回應帶 `FunctionError` |
| `not_json_object` | 同步呼叫的回應不是 JSON 物件 |
| `timeout` | 連線或讀取逾時 |
| `connection_error` | 連不上 Lambda 服務 |
| `invoke_error` | 其他 AWS 錯誤，帶錯誤代碼與 HTTP 狀態碼 |
| `malformed_response` | 非同步呼叫的狀態碼不是 202 |

- `invoke_sync` 與新的 `invoke_async_by_name` 都只拋出這一種失敗；既有的 `ServiceThrottledError`（`throttled`）與 `ServiceInvocationError`（`function_error`、`not_json_object`）改成它的子類別，既有的 `except` 不用改。逾時、連線錯誤與其他 AWS 錯誤以前直接拋出 botocore 的例外，現在包成 `ServiceCallFailure`。
- 逾時與連線錯誤依 botocore 的例外類別判斷：邊界測試放寬成 `workers.py` 可以匯入 `botocore.config` 與 `botocore.exceptions`，其他模組照舊不行。
- 03 的 `jobs.client` 再加上它自己判斷的 `malformed_response`、`unknown_error_code`、`request_too_large`；04 的 `submission_forward` 直接用 `kind` 當 `outcome`。

**派送方式**：`workers.py` 新增 `invoke_async_by_name(function_name, payload, *, max_attempts=1, connect_timeout_seconds=2, read_timeout_seconds=3)`。

- 以 `InvocationType: "Event"` 呼叫指定名稱的函式。client 以 `botocore.config.Config(retries={"total_max_attempts": max_attempts, "mode": "standard"}, connect_timeout=..., read_timeout=...)` 建立。
- 派送用預設值，只呼叫一次，和 Go 的 `aws.NopRetryer` 一致；03 的寫回傳 `max_attempts=2`。
- 失敗時拋出 `ServiceCallFailure`。

**結果分類比照 Go 的 `isDefiniteRejectionStatus`**：判斷寫在 `ServiceCallFailure.is_definite_rejection`，`kind` 是 `invoke_error` 且 HTTP 狀態碼是 400、403、404、413 時為真。

| 結果 | 情況 | 處理 |
| --- | --- | --- |
| 已確認 | `StatusCode` 是 202 | 回 202 |
| 確定拒絕 | `is_definite_rejection` 為真 | 呼叫 `reject_dispatch` |
| 結果不明 | 其他所有 `ServiceCallFailure`，以及任何其他例外 | 回 503，任務維持處理中 |

- `dispatch_failure` 紀錄的欄位取自例外：`error_type` 是 `ServiceCallFailure` 包住的底層例外的類別名稱（沒有底層例外時用 `ServiceCallFailure` 子類別的名稱，比照 Go 記底層錯誤的型別）；`error_code`、`error_http_status` 取自 `ServiceCallFailure` 的同名欄位，沒有就不寫。
- **逾時的估計**：`connect_timeout=2`、`read_timeout=3` 是估計值，讓派送最多約 5 秒，加上 `create`，仍在任務服務的 10 秒上限內。演練記錄實際的 `Duration`，冷啟動時超過 5 秒就在 04 調整（04 起新路由才有真正的流量）。

**派送事件**：`{"_async_worker": true, "_worker_type": "photos", "job_id"}`。

- 不帶 `blog_url`，比照 Go 的 `WorkerEvent`，worker 從 `claim` 回傳的任務取得網址，事件與任務的內容不會不一致。
- 02 部署後照片函式仍是舊 worker（讀 `event["blog_url"]`），但這時沒有人呼叫這條路由，所以不會有這種事件送到舊 worker。

**不呼叫 `confirm_dispatch`**：沿用封存的 01 決策。

- 一般任務在被認領前都算沒有受理，`create` 重送時回 `dispatch`、再派送一次，第二個 worker 的 `claim` 得到 `already_claimed` 而結束。
- 少一次同步寫入，提交更快。
- 代價是同一把 key 在認領之前重送會多一次 worker 呼叫，只多一次 Lambda 冷熱啟動，不會重複擷取。

**函式名稱**：讀 `EXTRACTION_FUNCTION_NAME`，每次請求才讀。沒設定時在 `create` 之前以 `RuntimeError` 結束，不建立任務，比照 `jobs/client.py` 讀 `JOB_SERVICE_FUNCTION_NAME` 的做法。

### 紀錄沿用 Go 的事件名稱與欄位

任務服務的提交入口印 `submit_rejected` 與 `dispatch_failure`（`helper.log_event`，不受 `DEBUG_MODE` 影響），事件名稱、欄位名稱與 `reason` 值都和 Go 相同。

- **哪些回應有紀錄**：400 與 409，以及派送結果不明之外的 503。派送結果不明時只印 `dispatch_failure`，和 Go 一樣。
- **`reason` 的值**（只會出現這四種，任務服務在同一個行程裡呼叫 `jobs.api`，沒有呼叫失敗這一類）：
  - `invalid_request`
  - `key_bound_to_other_job`
  - `key_used_for_other_article`
  - `job_service_rule_error`
- **理由**：
  - 03、04 上線後要用同一組 Logs Insights 查詢看兩種任務的提交，名稱一致才查得到。
  - 擁有者的命名規則：跨語言名稱一致。
- 紀錄不放網址、函式名稱、ARN 或帳號 ID。

### 任務服務以照片函式的名稱授權與設定，不用 Ref 或 GetAtt

`JobServiceRole` 的內嵌政策加一個 statement（Sid `LambdaExtractionInvoke`），只允許 `lambda:InvokeFunction`。

- **Resource**：照片函式不帶版本的 ARN，與它加上 `:*` 的 ARN。
- **名稱的組法**：和 `LambdaSelfInvoke` 相同，`PythonFunctionName` 有值時用它，否則用 `${AWS::StackName}-python-photo-parser`。
- **環境變數**：`JobServiceFunction` 加 `EXTRACTION_FUNCTION_NAME`，值用同一個 `!If`。
- **理由**：03 會讓照片函式以 `!Ref JobServiceFunction` 取得任務服務的名稱。如果這裡用 `!Ref PythonFunction` 或 `!GetAtt PythonFunction.Arn`，兩支函式會互相依賴，CloudFormation 會拒絕整個模板。打包服務與任務服務之間已經用同樣的寫法避開。
- **合約測試**：`infra/contract/shared/photo_resources_test.go` 的 `TestJobServiceRoleCannotInvokeAnyFunction` 改寫成只能呼叫照片函式，`TestJobServiceRoleInlinePolicy` 的 statement 數從 3 改成 4，`TestJobServiceFunctionSettings` 加上環境變數的檢查。

### 共用範例加入一般任務，Go 測試列名略過它不送的範例

`contracts/job/operations.json` 加上以下範例：

- `create_regular_new`、`create_regular_replay_expired`：一般任務的建立，以及逾期後重送。
- `create_conflict_regular_on_ai`：AI 任務的 key 被一般任務重送，回 `conflict`。
- `claim_regular`、`claim_legacy_without_parser`：認領一般任務，以及認領沒有 `parser` 的舊任務。
- `save_extraction_log_saved`、`save_extraction_log_claim_mismatch`、`save_extraction_log_not_found`、`save_extraction_log_bad_request`：保存擷取 log 的四種結果。

Python 的 `tests/test_job_operation_contracts.py` 要求每個操作至少一個範例，`save_extraction_log` 也算在內。

Go 的 `TestJobServiceClientMatchesSharedExamples` 對每個範例都要有預期結果。新增 `examplesNotSentByGoClient`（以範例名稱列出 Go 客戶端不會送出的範例），測試略過清單裡的範例。清單裡的名稱若不在檔案裡也會失敗，清單才不會留下過期的名稱。

- **理由**：一般任務的範例對 Go 沒有意義，但新範例仍要逼 Go 測試做一次決定。只看 `parser` 或 `op` 自動略過，會讓 Go 漏掉之後真的需要處理的範例。
- Go 測試檔會被 Dockerfile 的 `COPY . .` 帶進映像，所以 Go bump patch（1.0.9 → 1.0.10）。

### Python patch，同一個 PR 先演練再上線

- **版號**：
  - Python patch（2.4.0 → 2.4.1）：沒有呼叫者，對使用者沒有差異；模板與程式都要部署。
  - Go patch（1.0.9 → 1.0.10）。
- **合併順序**：同一個 PR；不需要和別的 PR 排順序，因為沒有呼叫者。
- **合併前**：
  - **在測試環境演練**：以 Deploy Test 部署分支的映像，再以 `naver-test-deployer` 用分支上的模板與測試參數檔建立變更清單、說明後執行（Deploy Test 的模板一律取自 `main`，不這樣做分支的模板不會套用到測試環境）。新路由還沒有呼叫者，照片函式也仍是舊 worker（讀事件的 `blog_url`），所以這次不從外部呼叫新路由；它的 AWS 接線（權限、環境變數、派送）在 04 的演練第一次端對端執行（04 起照片函式把提交轉給這條路由）。這次演練要確認：
    - 部署後任務服務的設定符合模板（用 `naver-readonly` 讀函式設定與角色政策）。
    - 既有的一般任務、AI 任務、任務進度與打包照常運作。
    - 記錄 14 項清單，比照 `02-switch-go-to-job-service` 任務 1.8，不含閒置測試與 GIF。
  - **預覽正式環境的變更清單**：模板變動只有 `JobServiceRole` 的政策與 `JobServiceFunction` 的環境變數，比照 `infra/README.md` 的發版檢查清單。
- **合併後**：正式確認與 01 相同，送一篇一般任務、一篇 AI 任務。

## Implementation Contract

**可觀察的行為**

- 內部請求：
  - `create`、`claim` 帶 `parser: "regular"` 時照 spec 處理，`"Regular"` 這類寫法回 `bad_request`。
  - `save_extraction_log` 依 spec 回 `{"ok": true}`、`not_found`、`claim_mismatch`、`bad_request`。
- HTTP：`POST /api/photos` 送到任務服務時，依 spec「The job service accepts regular job submissions」回應、建立 `parser: "regular"` 的任務並派送。這條路由在正式環境還收不到請求。
- 照片函式、Go、Web、API Gateway：行為完全不變。

**介面與資料形狀**

- 任務文件：一般任務多了 `parser: "regular"`、`dispatch_confirmed_at`、`worker_claimed_at`（形狀同 `contracts/job/cases.json` 的 `new_pending`）。
- `data_models.JobServiceOperation` 多一個 `SAVE_EXTRACTION_LOG = "save_extraction_log"`；Go 不新增常數，因為它不送這個操作。
- `workers.invoke_async_by_name(function_name: str, payload: dict, *, max_attempts: int = 1, connect_timeout_seconds: int = 2, read_timeout_seconds: int = 3) -> None`，失敗時拋出 `workers.ServiceCallFailure`。
- `workers.ServiceCallFailure`（`kind`、`error_code`、`error_http_status`、`is_definite_rejection`）與 `data_models.CallFailureKind`；`ServiceThrottledError`、`ServiceInvocationError` 改成它的子類別。
- `jobs.submission.submit_regular_job(job_id: str, blog_url: str) -> jobs.submission.RegularJobSubmission`。
- 模板：`JobServiceRole` 的 Sid `LambdaExtractionInvoke`；`JobServiceFunction` 的 `EXTRACTION_FUNCTION_NAME`。

**失敗模式**

- `EXTRACTION_FUNCTION_NAME` 沒設定：函式錯誤，不建立任務。
- 派送結果不明：回 503，任務維持處理中。
- 派送確定拒絕：任務變成 `failed`，回 500。
- `save_extraction_log` 遇到 S3 錯誤：函式錯誤，呼叫端在 03 只記錄、不影響任務。

**驗收**

- 在 devcontainer 執行：
  - Python：`ruff check`、`ruff format --check`、`python -m unittest`，含邊界測試與路由表比對。
  - Go：`gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`。
  - 合約測試：`infra/contract` 的 `go test -race -count=1 ./...`，以及 `cfn-lint infra/photo-resources.yaml`。
- 演練、變更清單預覽與正式確認的紀錄寫在 tasks.md 對應任務下方。

**範圍**

- **在範圍內**：上述任務服務的程式、模板、共用範例、Go 測試、文件與版號。
- **不在範圍內**：照片函式的程式、Web、API Gateway、Go 的程式。

## Risks / Trade-offs

- [任務服務的 10 秒上限要容納冷啟動、`create` 與派送] → 估計的上限是 `create` 最多 3 次條件寫入，加上派送最多約 5 秒。04 的演練第一次真的走這條路時，記錄 `Init Duration` 與 `Duration`；冷啟動時超過 5 秒，就在 04 把任務服務的逾時調高（模板），並讓 `read_timeout` 跟著調整。
- [一般任務的提交與 `GET /api/jobs/{job_id}` 的輪詢，共用任務服務的並行名額] → 04 上線後才會發生。沿用 #70 的三個觀察訊號，出現時再評估節流或拆分（Non-Goal）。
- [新路由的 AWS 接線在 03 之前沒有端對端執行過] → 02 用單元與流程測試涵蓋邏輯，用 `naver-readonly` 確認部署的權限與環境變數；03 的演練是第一次真的認領（任務仍由照片函式建立），04 的演練是第一次經這條路由提交與派送，失敗時該 change 不合併。
- [Python 與 Go 對欄位名稱大小寫不同、base64 本文的處理不同] → 只有直接呼叫 API 的人會送這種請求；spec 寫明 Python 的行為。

## Migration Plan

1. 實作與驗證：任務 1.1–1.7。
2. 測試環境演練（任務 2.1）與正式環境變更清單預覽（任務 2.2）。
3. 開 PR、審查、合併（任務 2.3）。Backend CD 部署 `backend-v2.4.1`，Backend Go CD 部署 `backend-go-v1.0.10`，之後做正式確認。
4. **回復**：revert 這個 PR，Python 與 Go 各 bump patch。
   - 這時沒有呼叫者，回復不影響使用者。
   - 03 上線之後也可以回復：三支函式用同一個映像，照片函式的 S3 權限保留到 06。Python 映像的回復下限要到 05 之後才改變，由 05 寫進 `infra/README.md`。
