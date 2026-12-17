## Context

路由切換 C（#69）分成六個依序上線的 change，這是第三個。前兩個已經備好：

- 01（`01-share-job-submission-rules`）：`blog_url.normalize_blog_url`。
- 02（`02-accept-regular-jobs-in-job-service`）：任務服務的 `claim` 接受 `parser: "regular"`，保存的任務沒有 `parser` 時當成一般任務；也新增了 `save_extraction_log`。

**現況**（`apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker`，2026-12-17 盤點）：

1. 以 `jobs.service.get_processing` 讀任務，不存在或不是處理中就印 `extraction_skipped`。
2. 算完成期限：Lambda 剩餘時間與任務期限較早者減 20 秒。照片函式逾時 120 秒，所以實際上大多是「開始後 100 秒」。
3. 檢查事件的 `blog_url`。
4. 背景計時器與主執行緒以 `_WriteClaim` 搶寫回權，結果以舊的 `jobs.service.complete`／`fail` 直接覆蓋任務文件；計時到期時在本機算 `timeout_result`。
5. 最後以 `jobs.service.save_extraction_log` 寫 log。

這段流程只要事件被重送就會重跑。Go 的 worker（`apps/backend-go/worker.go`）從 1.0.7 起已經改經任務服務：`claim`、非同步 `complete`／`fail`、`timed_out`、256 KiB 檢查。

**提交仍是舊的**：照片函式的 `POST /api/photos` 以舊的 `jobs.service.create` 建立任務（沒有 `parser`，期限 300 秒），再以 `invoke_async` 派送帶 `job_id` 與 `blog_url` 的事件。狀態查詢的 `status` action 也在照片函式裡直接呼叫 `jobs.service.get`。這兩條路徑都留到 04。

## Goals / Non-Goals

**Goals:**

- 擷取 worker 只經任務服務讀寫任務與 log，規則和 Go 的 worker 一致。
- 每個任務最多擷取一次，寫進共用的 `photo-jobs`。
- Python 呼叫任務服務時也留下和 Go 相同的 `job_service_call` 紀錄。
- 移除 worker 不再使用的舊寫回函式。
- 單獨上線、單獨回復，不影響提交與 action。

**Non-Goals:**

- **提交交給任務服務、移除 action、一般任務改成 8 分鐘期限**：`04-forward-photo-submissions-to-job-service`。
- **API Gateway 改接任務服務**：`05-point-photo-route-at-job-service`。
- **收回照片函式的 S3 權限、`PACKAGER_FUNCTION_NAME`、`LambdaSelfInvoke`**：`06-retire-photo-function-routes`。舊的提交與狀態查詢在 04 之前仍讀寫 `jobs/`。
- **記憶體用完的根本解法**：#125。

## Decisions

### 把 worker 的改動獨立成一個 change

擁有者 2026-12-17 原本同意的是五個 change，其中第三個同時改 worker 與提交。起草時發現這一步要改的需求約有 20 條，worker 與提交兩件事其實可以分開上線，所以拆成兩個 change，總數變成六個：

- **03（這個）**：只換 worker。worker 用的 `claim` 能認領舊提交建立的任務，因為 02 讓沒有 `parser` 的任務當成一般任務。worker 也不讀事件的網址，所以舊提交派送的事件（帶 `blog_url`）與 02 的派送事件（只帶 `job_id`）都能處理。
- **04**：提交交給任務服務、移除 action。

**理由**：

- worker 的改動（認領、計時、非同步寫回、log）風險最高，單獨演練與正式確認，出問題時只回復它，不會連帶讓舊頁面的 action 回來又消失。
- 04 變成以刪除與 spec 改寫為主，審查時不會和 worker 的改動混在一起。

**替代方案**：維持五個 change，在同一個 PR 改 worker 與提交。不採用，因為 Python major 的 PR 會同時帶進兩種風險，回復也只能一起回復。

### worker 依 claim 的結果決定下一步，比照 Go 的 claimJob

每次執行以 `uuid.uuid4()` 產生小寫的認領代號，Lambda 的 `context.aws_request_id` 記成 `request_id`，`parser` 固定是 `"regular"`。

| `claim` 的結果 | worker 的處理 | `extraction_skipped` 的 `reason` |
| --- | --- | --- |
| 回傳任務 | 繼續 | 無 |
| `not_found`、`not_processing` | 結束，不回錯誤 | `job_not_processing`（沿用既有值，既有的查詢照常可用） |
| `already_claimed` | 結束，不回錯誤 | `already_claimed` |
| `expired` | 結束，不回錯誤；任務服務已寫入逾時失敗 | `job_expired` |
| `conflict`、`malformed`、`bad_request` 等其他規則錯誤 | 結束，不回錯誤，另帶 `error_code` | `claim_refused` |
| `unavailable`，或被 Lambda 節流 | 以錯誤結束，Lambda 重送 | 不印 |
| 其他呼叫失敗（函式錯誤、逾時、回應形狀不對） | 以同一個代號再認領一次；再失敗就以錯誤結束 | 依第二次的結果 |

**為什麼這樣分**：

- 規則錯誤代表重送也不會成功，所以正常結束，免得 Lambda 白白重送兩次。Go 對 `conflict` 會讓 Lambda 重送，是 #70 交接第 4 點記錄的已知缺口；Python 不照抄。
- 被節流時這次呼叫沒有執行，重送是安全的。
- 結果不明時，任務服務可能已經寫入認領；以同一個代號重送會拿到已保存的任務（`claim` 的規則），所以不會被自己擋成 `already_claimed`。

### 不讀事件的網址，改用認領回來的任務

worker 只從事件取 `job_id`，網址取自 `claim` 回傳的任務，再經 `normalize_blog_url`：

- 02 的派送事件只帶 `job_id`，比照 Go 的 `WorkerEvent`。
- 照片函式舊程式派送的事件帶 `blog_url`，但任務文件裡存的是同一個值；改用任務的值，事件與任務就不可能不一致。

網址不合格時（只會是 01 之前建立的舊任務）的順序：

1. 印 `extraction_rejected`。
2. 送 `fail`。
3. 保存 log。

過去要「先存 log 再標失敗」，是因為任務一失敗，Lambda 重送就會被開始前的檢查略過；現在重送一律得到 `already_claimed`，順序不再影響能不能補完。

### 完成期限以認領回來的任務計算，已過期限就送 timed_out

完成期限的算法不變：Lambda 剩餘時間與 `expires_at` 較早者減 20 秒。`expires_at` 改取自認領回來的任務；`claim` 保證處理中的任務 `expires_at` 是整數，所以不再需要 `regular_job_deadline` 的推算。

認領成功、但完成期限已過時（例如 Lambda 在任務快到期時才重送事件）：

- 舊的做法：略過、不寫入。
- 新的做法：印 `extraction_skipped`（`finishing_deadline_passed`），再送 `fail` 的 `timed_out: true`。

任務已經被這次執行認領，略過的話只能等期限到才收斂；比照 Go「認領後已沒有時間就不呼叫解析器，送 `timed_out`」。

### 以非同步的 complete／fail 寫回，大小檢查在 jobs.client

寫回改成 `jobs.client.complete(job_id, claim_token, result)` 與 `jobs.client.fail(job_id, claim_token, *, result=None, timed_out=False)`。

**呼叫方式**：以 02 新增的 `workers.invoke_async_by_name` 非同步送出，`max_attempts=2`、`connect_timeout_seconds=1`、`read_timeout_seconds=1`。

- **重試一次**：只送一次的話，偶發的連線逾時或節流就會丟掉已經擷取好的結果，任務要等期限才收斂成逾時失敗。Go 的非同步呼叫也沿用 SDK 的重試。
- **重送是安全的**：同一個認領代號的 `complete` 送到兩次，第二次回 `not_processing`（`status: "completed"`），不改任務；這種 `job_result_ignored` 本來就不算被丟掉的結果。
- **時間上限**：每次嘗試最多等連線 1 秒、回應 1 秒；botocore standard 模式第一次重試前最多等 1 秒（節流）或 0.05 秒（其他暫時錯誤）。所以一次寫回最多約 5 秒（2 × 2 秒 + 1 秒）。這是依 botocore 的設定推算；回應帶 `x-amz-retry-after` 標頭時會等更久，演練以 `job_service_call` 的 `duration_ms` 確認。
- 非同步呼叫只要排進佇列就回 202，不等任務服務執行，所以回應等 1 秒足夠。
- 重試在 botocore 裡面完成，一次呼叫只印一行 `job_service_call`。

**大小檢查**比照 Go 的 `maxAsyncRequestBytes`：

- 以實際要送出的 JSON 文字長度判斷，超過 262144 位元組（256 KiB）就不送；剛好 262144 位元組仍送。
- 不送時，`jobs.client` 拋出 `jobs.client.RequestTooLargeError`，並記一筆 `outcome: "request_too_large"` 的 `job_service_call`。
- worker 收到之後改送內容很小的 `fail`：
  - 原本是 `complete`：用 Go 的 `resultTooLargeMessage`「解析出來的照片資料太多，無法保存，請改用照片較少的文章。」。
  - 原本是 `fail`（擷取的錯誤清單或例外訊息太長）：用 02 的一般任務失敗訊息「照片擷取失敗，請稍後再重新提交。」。
- 兩種情況都印 `result_too_large`，欄位和 Go 相同。
- 改送的結果形狀是擷取結果的形狀（三個計數為 0、`image_urls` 空、`errors` 只有一句），和 `reject_dispatch` 的失敗結果一致，Web 讀 `errors` 的第一則即可。

**送出失敗**（Lambda 不接受非同步呼叫）：先照常保存 log，再讓這次呼叫以錯誤結束，比照 Go 送出失敗時回傳錯誤。Lambda 重送時會得到 `already_claimed`，任務之後由期限收斂。

### 計時到期改送 timed_out，寫回權維持原本的做法

`_WriteClaim`（主執行緒與計時器只有先取得的一方能寫）與「等逾時處理最多 10 秒」（`_TIMEOUT_HANDLER_WAIT_SECONDS`）都不變。計時器取得寫回權後依序做三件事：

1. 送 `fail` 的 `timed_out: true`（最多約 5 秒，見上一個決策）。
2. 停止瀏覽器行程（只掃描行程表並送出停止訊號，估計不到 1 秒，演練記錄實際時間）。
3. 保存 log（同步、只送一次，連線最多 1 秒、回應最多 3 秒，合計最多 4 秒）。

**時間的預算**：

- 三步的上限相加約 10 秒（5 + 不到 1 + 4），不超過主執行緒等候的 10 秒，逾時處理不會延續到同一個執行環境的下一次呼叫。
- 整條逾時路徑不超過完成期限預留的 20 秒（`_FINISH_RESERVE_SECONDS`）：計時器從完成期限開始；擷取在逾時處理期間回傳時，主執行緒最多等 10 秒，再做結束清理與最後一次保存 log（最多 4 秒），合計約 15 秒。
- **先停瀏覽器、再保存 log**：保存 log 是三步裡最慢的同步呼叫。先停瀏覽器，卡在 Playwright 的主執行緒才會盡早結束，保存的 log 也包含停止瀏覽器的紀錄；現在的順序（先存 log 再停瀏覽器）會讓 log 少掉最後一步。
- 測試以替身確認三步的順序與每一步的上限設定；實際花的時間由演練記錄。

和現在相比還有兩點不同：

- 逾時結果改由任務服務寫入（`timeout_result(job, now)`），worker 不再自己算。
- 寫回權仍然重要：計時器送出 `timed_out` 之後，主執行緒才回傳的結果不送。任務服務雖然也會因任務已失敗而回 `not_processing`，但那筆 `complete` 會被記成 `job_result_ignored`，造成誤報。

### 擷取 log 由任務服務代存，保存失敗只記錄

只要認領成功，worker 最後一定呼叫 `jobs.client.save_extraction_log(job_id, claim_token, logs)`，同步、只送一次，連線最多等 1 秒、回應最多等 3 秒（理由見上一個決策的時間預算）。這包括略過擷取（期限已過）與網址不合格兩種情況。

- **冷啟動的風險**：任務服務冷啟動超過 3 秒時，這次保存會失敗，只少一份除錯資料；演練記錄 `save_extraction_log` 的 `duration_ms` 與任務服務的 Init Duration。

- **保存失敗**（被節流、函式錯誤、`claim_mismatch` 等任何原因）：印 `{"event": "extraction_log_not_saved", "job_id", "error_type"}`，不重試，也不讓這次呼叫失敗。
- **和打包的做法一致**：命名與欄位比照 `package_log_not_saved`。
- **為什麼不讓這次呼叫失敗**：如果以錯誤結束，Lambda 重送只會得到 `already_claimed`，一樣補不回 log，只是多兩次呼叫。

擁有者 2026-12-17 決定擷取 log 由任務服務代存，見 02 的決策。

### jobs.client 擴充四個操作，每次呼叫都記錄 job_service_call

`jobs/client.py` 新增 `claim`、`complete`、`fail`、`save_extraction_log`。

**錯誤還原**：

- 同步操作的規則錯誤沿用 `jobs.errors` 的具名例外：
  - `not_found` → `JobNotFoundError`
  - `not_processing` → `JobNotProcessingError(status)`
  - `already_claimed` → `JobAlreadyClaimedError`
  - `expired` → `JobExpiredError`
  - `claim_mismatch` → `ClaimMismatchError`
  - `conflict` → `JobRequestMismatchError(field)`
  - `malformed` → `MalformedJobError`
  - `unavailable` → `JobConflictError`
- 認得、但沒有具名例外的代號（目前只有 `bad_request`）：worker 用的四個操作拋出 `jobs.client.JobServiceRuleError`，帶 `code`。worker 把它和 `conflict`、`malformed` 一樣當成規則拒絕，印 `claim_refused` 並正常結束；Lambda 重送同一個事件一樣會被拒絕，以錯誤結束只會多兩次呼叫。
- 不認得的代號與形狀不對的回應：拋出 `workers.ServiceInvocationError`，`kind` 是 `unknown_error_code` 或 `malformed_response`（02 的呼叫失敗分類）。worker 把它當成結果不明，以同一個代號再認領一次，比照 Go 把 `unknown_error_code` 當成呼叫失敗。
- 既有的 `get_packageable` 不變：`bad_request` 與 `unavailable` 照舊拋出 `ServiceInvocationError`，打包的錯誤處理不必改。
- 這樣 worker 可以用 `except` 分流，不必自己讀錯誤代號。

**`job_service_call` 紀錄**：

- 每次呼叫（含打包服務既有的 `get_packageable`）都印一行，事件名稱、欄位名稱與 `outcome` 的值都沿用 Go 的 `job_service_call`。
- 呼叫失敗的 `outcome` 直接用 02 的 `ServiceCallFailure.kind`（`throttled`、`function_error`、`timeout`、`connection_error`、`invoke_error`、`not_json_object`、`malformed_response`），再加上 `jobs.client` 自己判斷的 `unknown_error_code` 與 `request_too_large`，值與 Go 的 `CallFailureKind` 相同。Python 沒有 Go 的 `canceled` 與 `request_not_built`。
- **理由**：
  - 演練與正式確認要量測 Python 每次呼叫任務服務的往返時間。
  - 現在打包服務呼叫任務服務失敗時，日誌只有除錯輸出。
  - 名稱與 Go 一致，同一個 Logs Insights 查詢可以換日誌群組直接用。

**共用範例**：`contracts/job/operations.json` 已有 `claim`、`complete`、`fail`、`save_extraction_log` 的範例（01、02）。新的 `tests/test_job_service_client_calls.py` 確認 Python 客戶端組出的請求等於範例的 `request`，比照 Go 的 `TestJobServiceClientMatchesSharedExamples`。

### job_result_ignored 帶 parser，被丟掉的付費結果只算 AI 任務

03 之後一般任務也經 `complete`／`fail` 寫回，結果拖過期限時一樣會印 `job_result_ignored`。現在的查詢（`op = "complete"` 且 `expired` 或 `not_processing` 加 `status = "failed"`）會把一般任務也算成被丟掉的付費結果。

- `reason` 是 `not_processing`、`claim_mismatch`、`expired` 時，紀錄多帶 `parser`：已保存任務的 `parser`，沒有或不是字串時是 `null`（03 之前建立的一般任務沒有 `parser`）。
- `not_found` 沒有任務、`bad_request` 沒有讀任務，`malformed` 很少見，這三種不帶 `parser`。
- **做法**：`JobNotProcessingError`、`ClaimMismatchError`、`JobExpiredError` 多帶已保存任務的 `parser`，`jobs/api.py` 印紀錄時取用。回應的內容不變，所以 Go 與共用範例不受影響。
- **查詢加上 `parser = "ai"`**：`apps/backend/CLAUDE.md` 與 `apps/backend-go/CLAUDE.md` 的「觀察被丟掉的付費結果」與 Logs Insights 範例一起改。一般任務的同類紀錄（`parser` 是 `regular` 或 `null`）另外看，量多代表擷取常拖過期限。
- **為什麼放在 03**：03 是第一個讓一般任務送 `complete` 的 change；規則不變，只多一個紀錄欄位。

### 照片函式記錄帶 action 的請求，作為 04 合併門檻的訊號

`POST /api/photos` 的請求本文通過嚴格檢查、而且帶 `action` 欄位時（不論值是什麼），照片函式在套用 action 規則之前印一行 `{"event": "legacy_action_request", "action": <值>}`。

- `action` 是 `download`、`status`、`package`、`package_status` 其中之一時記原值；其他值（含不是字串）一律記成 `unknown`，紀錄不帶使用者送來的任意文字。
- 本文不合格的請求照舊回 400，不印。
- 不受 `DEBUG_MODE` 控制，寫在照片函式的日誌群組；04 拿掉 action 時這筆紀錄跟著移除。
- **為什麼要這筆紀錄**：Web 1.9.0 起的提交不帶 `action`，帶 `action` 的請求只會來自 1.8.2 以前的舊頁面（舊頁面每 3 秒送一次 `status`）。04 的合併門檻因此可以是「連續幾天 0 筆」，不必再用 API Gateway 請求數與一般任務數的比例估計舊頁面還在不在。

### 移除 worker 不再使用的舊函式，保留提交與狀態查詢用的

**移除**：

- `jobs.service` 的 `complete`、`fail`、`get_processing`、`save_extraction_log`。
- 只有它們使用的 repository 函式。實作時以搜尋呼叫者確認，例如 `update_job_status`；`write_extraction_log` 仍由 02 的操作使用，保留。

**保留**：

- `jobs.service.create`：照片函式的提交還在用，04 移除。
- `REGULAR_JOB_LIFETIME_SECONDS`：04 之後仍保留，給 `regular_job_deadline` 處理沒有整數 `expires_at` 的舊一般任務（期限退回 300 秒）。
- `jobs.service.get`、`regular_job_deadline`：狀態查詢與收斂舊任務都在用。

**新的邊界測試**：`extraction` 套件不能匯入 `jobs.service`、`jobs.repository` 與 `storage`，只能經 `jobs.client`。照片函式整體在 04 之前仍會因 `routes.photos` 載入 `jobs.service`，所以這次只看守 `extraction` 這一層。

### 模板：照片函式可以呼叫任務服務，S3 權限暫時保留

照片函式的受管政策（`PythonPolicy`）加 Sid `LambdaJobServiceInvoke`，`lambda:InvokeFunction` 的 Resource 是任務服務的 ARN 與它加上 `:*` 的 ARN，寫法比照打包服務角色的同名 statement。照片函式加環境變數 `JOB_SERVICE_FUNCTION_NAME: !Ref JobServiceFunction`。

- **不會互相依賴**：02 讓任務服務以名稱組出照片函式的 ARN 與 `EXTRACTION_FUNCTION_NAME`，沒有 `Ref`／`GetAtt` 指向 `PythonFunction`，所以照片函式這邊用 `!Ref`、`!GetAtt` 指向任務服務是安全的。
- **S3 權限（`S3JobStorage`）不收**：
  - 舊的提交與狀態查詢還在照片函式裡讀寫 `jobs/`。
  - 部署當下還在執行的舊 worker 也會直接寫 `jobs/`。
  - 06 才收回。
- **合約測試**：`infra/contract/shared/photo_resources_test.go` 的 `TestJobServiceFunctionNameOnlyOnPackager` 改成「只有打包服務與照片函式有」，照片函式能呼叫的對象加上任務服務。

### Python minor，單獨演練與上線

**版號**：Python minor（2.4.1 → 2.5.0）。Lambda 重送不再重跑擷取，記憶體用完的文章不再有第二次機會，使用者看得到差異。

**合併前**：

- **在測試環境演練**：以 Deploy Test 部署分支的映像，再以 `naver-test-deployer` 用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單、說明後執行（Deploy Test 的模板一律取自 `main`，不這樣做分支的模板不會套用到測試環境）。之後用 Claude in Chrome 從本機 Web 開發伺服器送一般任務與 AI 任務，確認：
  - 一般任務經新 worker 完成。
  - 照片函式的日誌有 `job_service_call`。
  - 任務服務的日誌沒有 `job_result_ignored`／`job_result_failed`。
  - 以舊頁面的請求形狀（`action: "status"`）送一次 `POST /api/photos`，照片函式印出 `legacy_action_request`。
- **記錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單，不含閒置測試與 GIF。
- **預覽正式環境的變更清單**：只有 `PythonPolicy` 與 `PythonFunction` 的環境變數、三支函式的映像。

**合併後**：正式確認各送一篇一般任務與 AI 任務。

## Implementation Contract

**可觀察的行為**

- worker：
  - 依 spec「Extraction worker publishes the job result」與「Python opens only Naver blog URLs」認領、擷取、寫回、保存 log。
  - Lambda 重送同一個事件時不再擷取（`photo-jobs`「Each photo job runs its extraction at most once」）。
- `jobs.client` 的每次呼叫印一行 `job_service_call`（`backend-job-service`「Python callers log every job service call」），打包服務的呼叫也一樣。
- 照片函式的提交、`status`、`package`、`package_status` 的回應不變。

**介面與資料形狀**

- `jobs.client` 新增：
  - `claim(job_id, claim_token, request_id) -> dict`
  - `complete(job_id, claim_token, result) -> None`
  - `fail(job_id, claim_token, *, result=None, timed_out=False) -> None`
  - `save_extraction_log(job_id, claim_token, logs) -> None`
  - 例外 `RequestTooLargeError`
  - 例外 `JobServiceRuleError`（帶 `code`）
- 新紀錄事件：`job_service_call`（照片函式與打包服務的日誌群組）、`extraction_log_not_saved`、`result_too_large`、`legacy_action_request`（照片函式）。
- `job_result_ignored` 在 `not_processing`、`claim_mismatch`、`expired` 時多帶 `parser`；任務服務的回應不變。
- `extraction_skipped` 的 `reason` 新增 `already_claimed`、`job_expired`、`claim_refused`（另帶 `error_code`）。
- 模板：`PythonPolicy` 的 Sid `LambdaJobServiceInvoke`；`PythonFunction` 的 `JOB_SERVICE_FUNCTION_NAME`。

**失敗模式**

- `claim` 被節流或回 `unavailable`：以錯誤結束，Lambda 重送。
- 結果不明（含不認得的代號）：同一個代號再認領一次。
- `claim` 回 `bad_request` 這類認得的規則錯誤：印 `claim_refused`，正常結束。
- 寫回送不出：保存 log 後以錯誤結束。
- 保存 log 失敗：只記錄。

**驗收**

- 在 devcontainer 執行：
  - Python：`ruff check`、`ruff format --check`、`python -m unittest`，含邊界測試。
  - 合約測試：`infra/contract` 的 `go test -race -count=1 ./...`，以及 `cfn-lint infra/photo-resources.yaml`。
- 演練、變更清單預覽與正式確認的紀錄寫在 tasks.md 對應任務下方。

**範圍**

- **在範圍內**：擷取 worker、`jobs.client`、舊寫回函式的移除、測試替身、模板與合約測試、文件與版號。
- **在範圍內，只加紀錄**：照片函式的路由只加 `legacy_action_request`，回應不變；任務服務只在 `job_result_ignored` 加 `parser`，規則與回應不變。
- **不在範圍內**：照片函式的 action 行為、任務服務的規則、Go 的程式、Web、API Gateway。

## Risks / Trade-offs

- [每個一般任務多出 2 次同步（`claim`、`save_extraction_log`；`claim` 結果不明時再多 1 次）與 1 次非同步（`complete` 或 `fail`）的任務服務呼叫，和 `GET /api/jobs/{job_id}` 的輪詢共用任務服務的並行名額（帳戶上限 10）]：
  - `claim` 被節流時交給 Lambda 重送；`complete` 送出後才被節流，由 Lambda 的非同步重試處理。
  - 沿用 #70 的三個觀察訊號：
    1. 任務服務日誌群組的 `job_result_ignored`（`op = "complete"`、`parser = "ai"`，且 `expired` 或 `not_processing` 加 `status = "failed"`）；一般任務的同類紀錄另外看。
    2. 同一個日誌群組的 `job_result_failed`。
    3. 任務服務的 `Throttles`、`Errors`、`AsyncEventsDropped`。
  - 另加照片函式日誌群組的 `job_service_call` 失敗筆數。
- [`claim` 最多要等兩次 15 秒的讀取逾時，佔用照片函式 120 秒中的時間] → 完成期限在認領之後才計算，擷取時間會跟著縮短，不會超過 Lambda 的逾時；演練記錄 `claim` 的 `duration_ms`。
- [記憶體用完的文章不再重跑，要等期限才失敗] → 這次一般任務的期限仍是 5 分鐘（舊提交建立），04 之後是 8 分鐘；擁有者 2026-12-17 已接受，根本解法在 #125。
- [部署當下的舊 worker 直接寫 `jobs/`，新 worker 經任務服務寫] → 照片函式的 S3 權限保留到 06；兩者對同一個任務只會有一個在執行（同一個事件只會送到一個執行環境），舊 worker 寫完之後，新 worker 的重送會得到 `not_processing`。
- [非同步寫回重試時，同一個結果可能送到兩次] → 任務服務對第二次回 `not_processing`（`status: "completed"`），不改任務；這種紀錄已排除在被丟掉的結果之外。
- [保存 log 的回應上限只有 3 秒，任務服務冷啟動時可能失敗] → 只少除錯資料，`extraction_log_not_saved` 留下紀錄；演練記錄任務服務的 Init Duration 與 `save_extraction_log` 的 `duration_ms`。

## Migration Plan

1. 實作與驗證：任務 1.1–1.9。
2. 測試環境演練（任務 2.1）與正式環境變更清單預覽（任務 2.2）。
3. 開 PR、審查、合併（任務 2.3）。Backend CD 部署 `backend-v2.5.0`，之後做正式確認。
4. **回復**：revert 這個 PR，再把後端版號改成比最新的 `backend-v*` tag 更新的 patch（2.5.0 之後沒有別的版本時是 2.5.1，在 `apps/backend` 執行 `uv version 2.5.1`；revert 之後檔案裡是 2.4.1，不要用 `uv version --bump patch`，會得到比已部署的 2.5.0 還舊的 2.4.2，見 `infra/README.md` 的「標準回復」）。
   - 舊 worker 直接讀寫 `jobs/`，照片函式的 S3 權限仍在，所以回復安全。
   - 回復後 `JOB_SERVICE_FUNCTION_NAME` 與呼叫權限也一起移除，舊程式不使用它們。
   - 已由新 worker 認領的任務帶著 `worker_claim_token`，舊 worker 不看這個欄位，照常寫回。
