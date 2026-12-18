## 1. 擷取 worker 改經任務服務（Python minor 2.4.1 → 2.5.0）

- [x] 1.1 依設計「jobs.client 擴充四個操作，每次呼叫都記錄 job_service_call」與「以非同步的 complete／fail 寫回，大小檢查在 jobs.client」，以及 spec「Python callers log every job service call」，擴充 `apps/backend/src/jobs/client.py`：
  - **新函式**：`claim`、`complete`、`fail`、`save_extraction_log`。
    - `claim` 走 `workers.invoke_sync`，讀取逾時沿用 `_READ_TIMEOUT_SECONDS`。
    - `save_extraction_log` 走 `workers.invoke_sync`，只送一次，連線 1 秒、回應 3 秒。
    - `complete`、`fail` 走 02 新增的 `workers.invoke_async_by_name`，`max_attempts=2`，連線與回應各 1 秒。
  - **錯誤還原**：規則錯誤還原成 `jobs.errors` 的具名例外；`bad_request` 拋出新的 `jobs.client.JobServiceRuleError`（帶 `code`）；不認得的代號與形狀不對的回應拋出 `workers.ServiceInvocationError`（`kind` 是 `unknown_error_code` 或 `malformed_response`）；既有 `get_packageable` 的行為不變。
  - **大小檢查**：`complete`、`fail` 的請求 JSON 超過 262144 位元組時不送，拋出 `RequestTooLargeError`。
  - **`job_service_call` 紀錄**：每次呼叫（含既有的 `get_packageable`）印一行，欄位與 `outcome` 依 spec；呼叫失敗的 `outcome` 取 `ServiceCallFailure.kind`。

  新增 `apps/backend/tests/test_job_service_client_calls.py`，涵蓋：
  - Call outcomes 範例表的每一列。
  - spec「Extraction worker publishes the job result」的 Call limits 範例表：四個操作的 client 設定（嘗試次數、連線與回應的逾時）。
  - `bad_request` 拋出 `JobServiceRuleError`、代號 `teapot` 拋出 `kind` 是 `unknown_error_code` 的 `ServiceInvocationError`。
  - 每個操作組出的請求等於 `contracts/job/operations.json` 中同操作範例的 `request`。
  - 剛好 262144 位元組仍送出。
  - 紀錄不含 `result`、`logs`、`blog_url`、`claim_token` 與函式名稱。

  `tests/test_job_service_packaging.py` 補上打包服務的 `job_service_call` 斷言。驗證：在 devcontainer 執行 `python -m unittest tests.test_job_service_client_calls tests.test_job_service tests.test_job_service_packaging`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.2 讓流程測試的替身能把非同步呼叫送到任務服務。`apps/backend/tests/flow_wiring.py` 的 `Backend.run_dispatched_workers` 依 `Event` 呼叫的函式名稱或 ARN，把事件交給照片函式、打包服務或任務服務的入口，任務服務的執行沿用自己的 log 清單（既有的 `mock.patch.object(helper, "_logs", [])`）。`flow_fakes.py` 的 `FakeLambda` 能安排下一次 `Event` 呼叫被拒絕；照片函式的環境變數 `JOB_SERVICE_FUNCTION_NAME` 指向任務服務替身。驗證：`apps/backend/tests/test_flow_fakes_lambda.py` 新增「送給任務服務的 `Event` 呼叫會執行任務服務入口」與「被安排拒絕的 `Event` 呼叫拋出錯誤、不記成已送出」兩個測試，在 devcontainer 執行 `python -m unittest tests.test_flow_fakes_lambda` 通過。
- [x] 1.3 [after: 1.1, 1.2] 依設計「worker 依 claim 的結果決定下一步，比照 Go 的 claimJob」「不讀事件的網址，改用認領回來的任務」「擷取 log 由任務服務代存，保存失敗只記錄」，以及 spec「Extraction worker publishes the job result」「Python opens only Naver blog URLs」「Each photo job runs its extraction at most once」，改寫 `apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker`：
  - **認領**：以新的 `uuid4` 認領代號與 `context.aws_request_id` 呼叫 `jobs.client.claim`，依結果略過、以錯誤結束，或以同一個代號再認領一次；`JobServiceRuleError` 印 `claim_refused` 並正常結束，不認得的代號當成結果不明。
  - **網址檢查**：檢查認領回來的任務的網址，不合格就印 `extraction_rejected`、送 `fail`、保存 log。
  - **擷取與寫回**：擷取後以 `jobs.client.complete`／`fail` 寫回。
  - **保存 log**：最後以 `jobs.client.save_extraction_log` 保存，失敗只印 `extraction_log_not_saved`。

  改寫 `apps/backend/tests/test_extraction_flow.py`，涵蓋 spec 情境：
  - 「Extraction worker publishes the job result」的 Publish the extraction outcome、Run the extraction worker for either kind of worker event、Store the extraction log for every outcome、Skip a job that the worker cannot claim（含 `bad_request` 列）、Leave the event to Lambda when the job service is busy、Claim again with the same token when the outcome is unknown、Claim again when the code is not recognized、Keep the outcome when the log cannot be stored、End with an error when the result cannot be sent。
  - 「Python opens only Naver blog URLs」的四個情境。
  - 「Each photo job runs its extraction at most once」的一般任務列：同一個事件送兩次，擷取替身只被呼叫一次。

  驗證：在 devcontainer 執行 `python -m unittest tests.test_extraction_flow`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.4 [after: 1.3] 依設計「完成期限以認領回來的任務計算，已過期限就送 timed_out」與「計時到期改送 timed_out，寫回權維持原本的做法」，以及 spec「Extraction worker publishes the job result」，完成 worker 的期限與大小處理：
  - **完成期限**：以認領回來的任務的 `expires_at` 計算；認領後已過期限時，印 `extraction_skipped`（`finishing_deadline_passed`）並送 `fail` 的 `timed_out: true`。
  - **計時器**：`_mark_job_timed_out` 依序送 `timed_out`、停止瀏覽器行程、保存 log（順序與時間預算見設計），不再在本機算逾時結果。
  - **大小檢查**：收到 `RequestTooLargeError` 時，改送設計指定的小 `fail`，並印 `result_too_large`。

  改寫 `apps/backend/tests/test_extraction_deadline.py`，涵蓋 spec 情境 Fail a job whose finishing deadline passed during the claim、Mark the job failed before Lambda stops the extraction（含三步的順序）、Finish before the job deadline when it comes first、Wait for the timeout handling before returning、Replace a request that is too large 的每一列；既有的真實計時器測試保留。驗證：在 devcontainer 執行 `python -m unittest tests.test_extraction_deadline tests.test_browser_cleanup` 通過。
- [x] 1.5 [after: 1.4] 依設計「移除 worker 不再使用的舊函式，保留提交與狀態查詢用的」：
  - **移除**：`apps/backend/src/jobs/service.py` 的 `complete`、`fail`、`get_processing`、`save_extraction_log`，以及 `apps/backend/src/jobs/repository.py` 中搜尋後確認已沒有呼叫者的函式。
  - **保留**：`create`、`get`、`regular_job_deadline` 與 `write_extraction_log`。
  - **邊界測試**：`apps/backend/tests/test_architecture_boundaries.py` 新增「`extraction` 套件不匯入 `jobs.service`、`jobs.repository`、`storage`」，違反時列出檔案與行號。

  驗證：
  - 暫時在 `extraction/naver.py` 加一行 `import jobs.service`，確認新測試失敗（確認後移除）。
  - 在 devcontainer 執行完整的 `python -m unittest`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.6 [after: 1.5] 依設計「job_result_ignored 帶 parser，被丟掉的付費結果只算 AI 任務」與 spec「The job service stores claimed results」，讓任務服務的 `job_result_ignored` 帶 `parser`：
  - **例外**：`apps/backend/src/jobs/errors.py` 的 `JobNotProcessingError`、`ClaimMismatchError`、`JobExpiredError` 多帶已保存任務的 `parser`（沒有或不是字串時是 `None`）；`apps/backend/src/jobs/service.py` 拋出時帶入。
  - **紀錄**：`apps/backend/src/jobs/api.py` 印 `job_result_ignored` 時，`reason` 是這三種才加 `parser`；回應內容不變。

  `apps/backend/tests/test_job_service_writes.py` 涵蓋 spec 的 Result outcomes 範例表（紀錄多 `parser: "ai"`）、Log the parser of an ignored result 的每一列、Log a result that arrives after a status query failed the job。驗證：在 devcontainer 執行 `python -m unittest tests.test_job_service_writes tests.test_job_operation_contracts`（共用範例不改也通過），以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.7 [after: 1.3] 依設計「照片函式記錄帶 action 的請求，作為 04 合併門檻的訊號」與 spec「Python accepts regular extraction jobs asynchronously」，在 `apps/backend/src/routes/photos.py` 的 `handle_photos` 套用 action 規則之前，請求本文帶 `action` 時印一行 `legacy_action_request`（四個已知值記原值，其他記 `unknown`）。`apps/backend/tests/test_extraction_flow.py` 涵蓋 spec 情境 Log a request that carries an action 的每一列（含不帶 `action` 與本文不合格時不印）。驗證：在 devcontainer 執行 `python -m unittest tests.test_extraction_flow tests.test_routes`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.8 依設計「模板：照片函式可以呼叫任務服務，S3 權限暫時保留」與 spec「Environments are defined by shared templates」「Python self-invocation accepts qualified function ARNs」「Packaging service owns package storage access」「Test extraction infrastructure can be provisioned independently」，修改 `infra/photo-resources.yaml`：
  - **權限**：`PythonPolicy` 加 Sid `LambdaJobServiceInvoke`，Resource 是任務服務的兩個 ARN。
  - **環境變數**：`PythonFunction` 加 `JOB_SERVICE_FUNCTION_NAME: !Ref JobServiceFunction`。
  - **註解**：檔頭「只有打包服務函式有這個變數」的說法改寫。
  - **合約測試**：`infra/contract/shared/photo_resources_test.go` 的 `TestJobServiceFunctionNameOnlyOnPackager` 改成只有打包服務與照片函式有；照片函式能呼叫的對象斷言改成剛好是自己、打包服務與任務服務（spec「Test extraction infrastructure can be provisioned independently」的 Limit what the test Python role can invoke）；`S3JobStorage` 仍在。
  - spectra-exclude: backend-ai-photo-parser / Rotate the API key without redeploying | 需要新的 Lambda 執行環境讀取 Secrets Manager 才能觀察；這個情境沒有被本變更修改，只是跟著被修改的需求「Test extraction infrastructure can be provisioned independently」一起帶進來，本變更只讓照片函式的角色多一個呼叫任務服務的權限，不改讀取金鑰的方式，以 add-go-agent-photo-parser 5.12 的輪替驗收為證據

  驗證：在 devcontainer 的 `infra/contract` 執行 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`，並執行 `cfn-lint infra/photo-resources.yaml`，全部通過。
- [x] 1.9 [after: 1.5, 1.6, 1.7, 1.8] 依設計「Python minor，單獨演練與上線」更新版號與文件：
  - **版號**：在 `apps/backend` 執行 `uv version --bump minor`，得到 2.5.0。
  - **`apps/backend/CLAUDE.md`**：
    - 擷取 worker 的流程、`jobs.client` 的新函式、`job_service_call`、`extraction_log_not_saved`、`result_too_large`、`extraction_skipped` 的新原因。
    - 「#69 要另外處理的五件事」的第 4、5 件標成已完成。
    - 舊寫回函式已移除。
    - `legacy_action_request`；`job_result_ignored` 的 `parser`。
    - 「觀察被丟掉的付費結果」的第 1 項查詢加上 `parser = "ai"`，並說明一般任務的同類紀錄另外看。
  - **`apps/backend-go/CLAUDE.md`**：「紀錄事件」的 Logs Insights 範例中，被丟掉的付費結果的查詢加上 `parser = "ai"`（只改文件，Go 不 bump）。
  - **其他文件**：`apps/backend/README.md` 的擷取段落；`infra/README.md` 的照片函式權限說明。

  驗證：
  - 在 devcontainer 執行 `uv sync --locked` 與 `python -m unittest tests.test_build_config_versions` 通過。
  - 內容審閱：文件提到的函式、事件、欄位、Sid 與 1.1–1.8 完成後的程式一致；兩份 CLAUDE.md 的查詢都含 `parser = "ai"`。

## 2. 演練與上線

- [x] 2.1 [after: 1.9] 在測試環境演練，做法見設計「Python minor，單獨演練與上線」。
  - **部署**：
    - 以 Deploy Test 部署分支（建置並推送映像；模板仍取自 `main`），執行 `gh workflow disable deploy-test.yml`。
    - 以 `naver-test-deployer` 用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單，`PythonImageUri` 沿用剛部署的值（做法見 `infra/README.md` 的「本機部署測試環境」），說明後執行。
  - **舊頁面的請求**：以 `curl` 送一次 `{"action": "status", "job_id": <剛才的任務>}` 到測試的 `POST /api/photos`，確認照片函式印出 `legacy_action_request`（`action: "status"`）。
  - **操作**：用 Claude in Chrome 操作本機 Web 開發伺服器（指向測試 API），各跑一次一般任務與 AI 任務、相簿、全部下載（ZIP 只存到 scratchpad），另送一篇不存在的文章看錯誤訊息。
  - **紀錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在本任務下方，並加記：
    - 照片函式日誌群組的 `job_service_call`（`claim`、`complete`、`save_extraction_log` 的 `duration_ms`）。
    - 照片函式的 Init Duration、Duration、Max Memory Used。
    - 任務服務的 Init Duration；`save_extraction_log` 與 `complete` 的 `duration_ms`（對照設計的時間預算：寫回 5 秒、保存 log 4 秒）。
  - **遮蔽**：紀錄中的帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。

  驗證：
  - 測試環境的變更清單只有 `PythonPolicy` 與 `PythonFunction`（Modify），沒有 `Replacement: True`。
  - 兩種任務都 `completed`、打包完成。
  - 照片函式沒有 `job_service_call` 失敗、`extraction_log_not_saved`、`result_too_large`、`Task timed out`。
  - 任務服務的 `job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。

  **演練紀錄（UTC 2026-12-17 18:44–18:55，分支 `3775e45`）**：

  - **部署**：Deploy Test run 50127726285 成功後執行 `gh workflow disable deploy-test.yml`。以 `naver-test-deployer` 建立變更集 `awscli-cloudformation-package-deploy-1797532954`：只有 `PythonFunction`（`Environment`，新增 `JOB_SERVICE_FUNCTION_NAME: test-photo-resources-python-jobs`）與 `PythonPolicy`（`PolicyDocument`，新增 Sid `LambdaJobServiceInvoke`，`S3JobStorage` 保留），兩者都是 Modify、`Replacement=False`；執行後 `UPDATE_COMPLETE`。
  - **舊頁面的請求**（curl）：`{"action":"status"}` 回 400「缺少 job_id 參數」、帶 `job_id` 的 `status` 回 500（該任務已逾時失敗）、`{"action":"bogus-action"}` 回 400「未知的 action」；照片函式印出 `legacy_action_request` 3 筆（`status` 2、`unknown` 1）。
  - **Web 操作**（Claude in Chrome，本機預覽指向測試 API；ZIP 以 API 取到 scratchpad，沒有下載到使用者的下載資料夾）：
    1. 一般任務 `edament/224238392216`（冷）：`POST /api/photos` 202（946 ms）→ 約 6 秒 completed、23 張 → 打包全部 completed（23 檔、82,847,249 bytes，ZIP `testzip` 無錯誤）。
    2. AI 任務 `b_melda/224502579003`：`POST /api/photos/agent` 202（996 ms）→ 約 12 秒 completed、111 張 → 打包全部 **failed**，畫面顯示「[Errno 28] No space left on device」：打包服務的 `/tmp` 是 512 MB，111 張原圖下載後再寫 ZIP 超過空間（打包程式在 03 沒有改動，根本原因見 #71）→ 改選取 5 張打包 completed（5 檔、8,427,724 bytes）。
    3. 不存在的文章 `edament/999999999999`（一般任務，熱）：completed、34 張（Naver 對不存在的文章編號顯示部落格的其他文章，和 02 演練相同，既有行為）。
    - 網路請求：提交都帶 `Idempotency-Key`，輪詢約每 3 秒一次，`GET /api/jobs/{job_id}` 88–108 ms，`GET /api/packages/{package_id}` 87–975 ms，`POST /api/packages` 440–3,315 ms（第一次含打包服務冷啟動）；CORS 預檢三條路由都回 204，允許 `content-type,idempotency-key`。console 只有瀏覽器擴充套件的訊息通道錯誤，沒有頁面程式的錯誤。截圖 8 張存在 scratchpad。
  - **記憶體用完的文章**（#125 的資料）：`14bogang/224508317507` 以一般任務送了 2 次，兩次都在擷取中 `Runtime.OutOfMemory`（17.4 秒、11.2 秒，Max Memory Used 2048 MB）；Lambda 以同一個 request id 重送，新 worker 的 `claim` 得到 `already_claimed`、印 `extraction_skipped`（`already_claimed`）而不再擷取，任務在建立後 300 秒由輪詢收斂成「照片擷取逾時，請重新提交文章。」。這是設計已接受的行為變更（Lambda 重送不再重跑擷取）；舊 worker 會在重送時再擷取一次。這兩個任務沒有擷取 log（行程被直接停掉）。
  - **照片函式**：Init Duration 4,029 ms（冷啟動一次）；成功擷取的 Duration 5,037 ms、4,735 ms，Max Memory Used 689–694 MB。`job_service_call`：`claim` ok 4 次（153–2,573 ms，2,573 ms 是任務服務冷啟動的那一次）、`already_claimed` 2 次（78–104 ms）；`complete` queued 2 次（61–72 ms）；`save_extraction_log` ok 2 次（214–228 ms）。沒有 `job_service_call` 失敗、`extraction_log_not_saved`、`result_too_large`、`extraction_rejected`、`Task timed out`；錯誤只有上述 2 次 `Runtime.OutOfMemory`。
  - **任務服務**：Invocations 214、Errors 0、Throttles 0、AsyncEventsDropped 0；Init Duration 914 ms、2,039 ms；Duration 平均 33.8 ms、p95 88.3 ms、最大 194.5 ms，Max Memory Used 82 MB。`complete` 的 `duration_ms`（照片函式端）61–72 ms、`save_extraction_log` 214–228 ms，都遠小於設計的時間預算（寫回 5 秒、保存 log 4 秒）。`job_result_ignored`（任何 `op`）與 `job_result_failed` 都是 0 筆，`http_route_unknown` 0 筆，沒有錯誤日誌。
  - **任務文件**（以 `naver-readonly` 唯讀讀取）：照片函式舊的 `create` 建立的任務沒有 `parser` 欄位，新 worker 以 `regular` 認領成功，寫入了 `worker_claimed_at`、`worker_claim_token`、`worker_request_id`；擷取 log 經任務服務保存（`48c553a1` 的 log 24,687 bytes）。
  - **Go**：AI 任務的 `create`、`confirm_dispatch`、`claim` ok（89–103 ms）、`complete` queued（18 ms）；Init 342.5 ms，worker Duration 10,481 ms、Max Memory Used 45 MB；沒有 WARN／ERROR。
  - **打包服務**：Init Duration 2,612 ms、586 ms；23 張打包的 worker Duration 9,286 ms、Max Memory Used 351 MB；111 張那次 13,744 ms、750 MB 後失敗；`get_packageable` ok 6 次（平均 86 ms）；沒有錯誤日誌、`image_host_blocked`、`package_log_not_saved`。

  驗證結果：變更清單符合（只有兩項 Modify、沒有重建）；一般任務與 AI 任務都 completed，打包有完成（AI 任務的「打包全部」因 #71 失敗，選取打包完成）；照片函式的四種失敗訊號都是 0；任務服務的 `job_result_ignored` 與 `job_result_failed` 都是 0 筆。
- [x] 2.2 [after: 2.1] 預覽正式環境 `prod-photo-resources` 的變更清單，做法比照 `infra/README.md` 的發版檢查清單；在 PR 合併前執行。驗證：變更只有 `PythonPolicy`、`PythonFunction` 的環境變數與三支函式的映像，沒有任何 `Replacement: True`；結果寫在本任務下方。

  **預覽結果（UTC 2026-12-17 18:57）**：以 `naver-root` 暫時啟用 `naver-prod-deployer`，用分支 `4e4d4bf` 的模板與 `infra/params/prod-photo-resources.json`、目前的 `PythonImageUri` 建立變更集 `awscli-cloudformation-package-deploy-1797533858`（不執行），檢視後刪除；金鑰已停用（`Inactive`，`InvalidClientTokenId` 確認）。
  - `PythonFunction`（Modify、`Replacement=False`）：只有 `Environment`，新增 `JOB_SERVICE_FUNCTION_NAME: prod-photo-resources-python-jobs`，沒有移除或改值；映像相同（預覽沿用目前的映像，三支函式的映像由 Backend CD 換）。
  - `PythonPolicy`（Modify、`Replacement=False`）：只有 `PolicyDocument`，新增 Sid `LambdaJobServiceInvoke`（`lambda:InvokeFunction`，資源是 `prod-photo-resources-python-jobs` 與它加上 `:*`），`S3JobStorage` 等原有四個保留。
  - 沒有其他資源變更，沒有任何 `Replacement: True`。

- [x] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`，並依設計「把 worker 的改動獨立成一個 change」說明這個 PR 只換 worker、提交與 action 不變），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：Backend CD 建立 `backend-v2.5.0`；執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 在正式 Web 各送一篇一般任務與 AI 任務，都 `completed`。
    - 部署後到確認時：
      - 照片函式日誌群組的 `job_service_call` 沒有持續的失敗，`extraction_log_not_saved` 是 0 筆。
      - 任務服務沿用三個訊號：`job_result_ignored`（`op = "complete"`、`parser = "ai"`，且 `expired` 或 `not_processing` 加 `status = "failed"`）、`job_result_failed`、`Throttles`／`Errors`／`AsyncEventsDropped`，都沒有異常。
  - **驗證**：紀錄寫在本任務下方。

  部署紀錄（時間皆為 UTC 2026-12-17；帳號 ID、API 主機與 bucket 名稱遮蔽，預先簽名網址不記錄）：
  - PR #176（`feat/move-extraction-worker-to-job-service`）：
    - CI 全部通過；`/code-review high` 沒有重要問題。
    - LKAIKit 審了三輪：
      - 第一輪 🟡：spec 寫「重試的呼叫各自印一行」，和設計與實作（SDK 內部的重試只印一行）不一致。已在 `d7ed5e8` 修正，同時把停止瀏覽器失敗時改成只記例外類別名稱、把放錯位置的 scenario 標註移回對應的測試；其餘可選建議記到 #81（issuecomment-7817476176）。
      - 第二輪 🟡：回復程序只寫「再 bump patch」，revert 後會得到 2.4.2。已在 `af5d6db` 把六處文件改成「版號要比最新的 `backend-v*` tag 新（`uv version 2.5.1`）」；逾時處理的時間預算剛好等於主執行緒的等候上限，這項不影響部署與維運，記到 #81（issuecomment-7817578529）。
      - 第三輪 🟢：沒有擋合併的問題。
    - 19:13:23 以 squash 合併為 `f4e7925`。
  - 正式部署：Backend CD（run 50135659953）建置映像 19:14:32–19:16:00、部署 19:16:09–19:19:53，建立 `backend-v2.5.0` 與 GitHub Release（19:21:19）。Backend Go CD（run 50135657109）只建置映像，Go 版號沒變，不部署。
  - 測試環境：執行 `gh workflow enable deploy-test.yml`（狀態回到 `active`）後，以 Deploy Test 部署 `main`（run 50137128476）：成功，部署的是 `f4e7925`，建置映像 19:21:51–19:24:07、部署 19:24:16–19:30:02，測試環境回到 `main` 的程式；Deploy Test 維持啟用。
  - 設定確認（`naver-readonly`）：
    - `prod-photo-resources` 是 `UPDATE_COMPLETE`（19:17:18）。任務服務（19:17:25）、打包服務（19:18:12）、照片函式 `naver-blog-image-downloader`（19:19:04）都是 `Successful`，三支的 CodeSha256 相同（`03fbde2e…`）。
    - 照片函式的環境變數是 `DEBUG_MODE`、`JOB_SERVICE_FUNCTION_NAME`、`PACKAGER_FUNCTION_NAME`、`S3_BUCKET_NAME`，`JOB_SERVICE_FUNCTION_NAME` 是 `prod-photo-resources-python-jobs`。
    - 照片函式的受管政策 `naver-blog-downloader-async-policy` 有 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`、`LambdaJobServiceInvoke`；`LambdaJobServiceInvoke` 只允許 `lambda:InvokeFunction`，Resource 只有 `arn:aws:lambda:ap-northeast-1:<ACCOUNT>:function:prod-photo-resources-python-jobs` 與加上 `:*` 的 ARN，沒有 Condition。
  - 正式 Web 的操作（19:22–19:24）：以 Claude in Chrome 開啟正式網站（Web 1.9.0），下載網址在頁面內換成 `#zip-ready`，擁有者的下載資料夾沒有新增檔案；請求送到 `<api>`。
    - 一般任務 `4883ecaa`，網址 `https://m.blog.naver.com/edament/224238392216`：
      - 提交與進度：`POST /api/photos` 202，5,215 ms（照片函式冷啟動 Init Duration 4,456.9 ms、Duration 212.16 ms）；提交後約 13 s `completed`、23 張。
      - 新 worker：`claim` ok 1,435 ms（任務服務冷啟動 Init Duration 942.91 ms）、`complete` queued 97 ms、`save_extraction_log` ok 198 ms；擷取 worker Duration 10,419.69 ms、690 MB。
      - 保存的任務：`blog_url` 是桌面版的正規網址，沒有 `parser` 欄位（照片函式舊的 `create` 建立，期限 300 秒），新 worker 以 `regular` 認領，寫入了 `worker_claim_token` 與 `worker_request_id`；擷取 log 經任務服務保存（24,681 bytes）。
      - 打包：`POST /api/packages` 202，2,863 ms（打包服務冷啟動 Init Duration 2,003.08 ms），約 7 s 後完成（23 檔、82,847,249 bytes，worker 6,175.95 ms、347 MB）。
    - AI 任務 `f2860818`，網址 `https://m.blog.naver.com/danharutravel/224192039897`：
      - 提交與進度：`POST /api/photos/agent` 202，783 ms（Go 冷啟動 Init Duration 180.96 ms）；約 6 s 後 `completed`、8 張；Go worker 3,219.41 ms、41 MB。
      - Go 的 `job_service_call`：`create` 167 ms、`confirm_dispatch` 119 ms、`claim` 107 ms，都是 ok；`complete` queued 48 ms。
      - `model_call` 是 `success`，`job_summary` 的 `selection_source` 是 `model`、`model_selected_count` 8：02 正式確認時的 HTTP 400 `api_error` 沒有再出現。
      - 打包：`POST /api/packages` 202，612 ms，約 3 s 後完成（8 檔、2,920,114 bytes）。
    - Web 這一側：兩個提交都帶 `content-type` 與 `idempotency-key`；`GET /api/jobs/{job_id}` 與 `GET /api/packages/{package_id}` 都帶 `Cache-Control: no-store`；console 沒有錯誤。
  - 錯誤檢查（部署開始 19:16:00 到 19:24:33，`naver-readonly`）：
    - 照片函式：沒有錯誤日誌（`[ERROR]`、Traceback、`Task timed out`、`AccessDenied`、`Runtime.OutOfMemory`）；`job_service_call` 只有上面三筆，都成功；`extraction_skipped`、`extraction_rejected`、`extraction_log_not_saved`、`result_too_large`、`worker_event_ignored` 都是 0 筆；`legacy_action_request` 0 筆。
    - 任務服務：沒有錯誤日誌；`job_result_ignored`（任何 `op` 與 `parser`）、`job_result_failed`、`http_route_unknown` 都是 0 筆；指標 Invocations 15、Errors 0、Throttles 0、AsyncEventsDropped 0；Duration 平均 67.2 ms、最大 174.7 ms，Max Memory Used 82 MB。
    - Go：沒有 ERROR、WARN、panic。打包服務：沒有錯誤日誌，`get_packageable` ok 4 次（平均 133.75 ms、最大 199 ms）。

  驗證結果：正式環境的設定與 2.2 預覽的變更清單一致；一般任務與 AI 任務都 `completed` 並完成打包；照片函式的 `job_service_call` 沒有失敗、`extraction_log_not_saved` 是 0 筆；任務服務的三個訊號都沒有異常。

## 3. 進度記錄

- [x] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 03 已完成：
  - 擷取 worker 經任務服務。
  - `extraction_skipped` 的新原因。
  - `job_service_call` 也出現在 Python 的日誌群組。
  - 04 要注意的事：舊的 `jobs.service.create` 與 `get` 仍在，04 移除提交後就只剩狀態查詢使用 `get`。
  - 03 的正式部署日期：04 的合併門檻（`legacy_action_request` 連續 0 筆的天數）從這天起算。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。
