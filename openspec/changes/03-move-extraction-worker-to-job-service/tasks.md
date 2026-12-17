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
- [ ] 1.3 [after: 1.1, 1.2] 依設計「worker 依 claim 的結果決定下一步，比照 Go 的 claimJob」「不讀事件的網址，改用認領回來的任務」「擷取 log 由任務服務代存，保存失敗只記錄」，以及 spec「Extraction worker publishes the job result」「Python opens only Naver blog URLs」「Each photo job runs its extraction at most once」，改寫 `apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker`：
  - **認領**：以新的 `uuid4` 認領代號與 `context.aws_request_id` 呼叫 `jobs.client.claim`，依結果略過、以錯誤結束，或以同一個代號再認領一次；`JobServiceRuleError` 印 `claim_refused` 並正常結束，不認得的代號當成結果不明。
  - **網址檢查**：檢查認領回來的任務的網址，不合格就印 `extraction_rejected`、送 `fail`、保存 log。
  - **擷取與寫回**：擷取後以 `jobs.client.complete`／`fail` 寫回。
  - **保存 log**：最後以 `jobs.client.save_extraction_log` 保存，失敗只印 `extraction_log_not_saved`。

  改寫 `apps/backend/tests/test_extraction_flow.py`，涵蓋 spec 情境：
  - 「Extraction worker publishes the job result」的 Publish the extraction outcome、Run the extraction worker for either kind of worker event、Store the extraction log for every outcome、Skip a job that the worker cannot claim（含 `bad_request` 列）、Leave the event to Lambda when the job service is busy、Claim again with the same token when the outcome is unknown、Claim again when the code is not recognized、Keep the outcome when the log cannot be stored、End with an error when the result cannot be sent。
  - 「Python opens only Naver blog URLs」的四個情境。
  - 「Each photo job runs its extraction at most once」的一般任務列：同一個事件送兩次，擷取替身只被呼叫一次。

  驗證：在 devcontainer 執行 `python -m unittest tests.test_extraction_flow`，以及 `ruff check`、`ruff format --check`，全部通過。
- [ ] 1.4 [after: 1.3] 依設計「完成期限以認領回來的任務計算，已過期限就送 timed_out」與「計時到期改送 timed_out，寫回權維持原本的做法」，以及 spec「Extraction worker publishes the job result」，完成 worker 的期限與大小處理：
  - **完成期限**：以認領回來的任務的 `expires_at` 計算；認領後已過期限時，印 `extraction_skipped`（`finishing_deadline_passed`）並送 `fail` 的 `timed_out: true`。
  - **計時器**：`_mark_job_timed_out` 依序送 `timed_out`、停止瀏覽器行程、保存 log（順序與時間預算見設計），不再在本機算逾時結果。
  - **大小檢查**：收到 `RequestTooLargeError` 時，改送設計指定的小 `fail`，並印 `result_too_large`。

  改寫 `apps/backend/tests/test_extraction_deadline.py`，涵蓋 spec 情境 Fail a job whose finishing deadline passed during the claim、Mark the job failed before Lambda stops the extraction（含三步的順序）、Finish before the job deadline when it comes first、Wait for the timeout handling before returning、Replace a request that is too large 的每一列；既有的真實計時器測試保留。驗證：在 devcontainer 執行 `python -m unittest tests.test_extraction_deadline tests.test_browser_cleanup` 通過。
- [ ] 1.5 [after: 1.4] 依設計「移除 worker 不再使用的舊函式，保留提交與狀態查詢用的」：
  - **移除**：`apps/backend/src/jobs/service.py` 的 `complete`、`fail`、`get_processing`、`save_extraction_log`，以及 `apps/backend/src/jobs/repository.py` 中搜尋後確認已沒有呼叫者的函式。
  - **保留**：`create`、`get`、`regular_job_deadline` 與 `write_extraction_log`。
  - **邊界測試**：`apps/backend/tests/test_architecture_boundaries.py` 新增「`extraction` 套件不匯入 `jobs.service`、`jobs.repository`、`storage`」，違反時列出檔案與行號。

  驗證：
  - 暫時在 `extraction/naver.py` 加一行 `import jobs.service`，確認新測試失敗（確認後移除）。
  - 在 devcontainer 執行完整的 `python -m unittest`，以及 `ruff check`、`ruff format --check`，全部通過。
- [ ] 1.6 [after: 1.5] 依設計「job_result_ignored 帶 parser，被丟掉的付費結果只算 AI 任務」與 spec「The job service stores claimed results」，讓任務服務的 `job_result_ignored` 帶 `parser`：
  - **例外**：`apps/backend/src/jobs/errors.py` 的 `JobNotProcessingError`、`ClaimMismatchError`、`JobExpiredError` 多帶已保存任務的 `parser`（沒有或不是字串時是 `None`）；`apps/backend/src/jobs/service.py` 拋出時帶入。
  - **紀錄**：`apps/backend/src/jobs/api.py` 印 `job_result_ignored` 時，`reason` 是這三種才加 `parser`；回應內容不變。

  `apps/backend/tests/test_job_service_writes.py` 涵蓋 spec 的 Result outcomes 範例表（紀錄多 `parser: "ai"`）、Log the parser of an ignored result 的每一列、Log a result that arrives after a status query failed the job。驗證：在 devcontainer 執行 `python -m unittest tests.test_job_service_writes tests.test_job_operation_contracts`（共用範例不改也通過），以及 `ruff check`、`ruff format --check`，全部通過。
- [ ] 1.7 [after: 1.3] 依設計「照片函式記錄帶 action 的請求，作為 04 合併門檻的訊號」與 spec「Python accepts regular extraction jobs asynchronously」，在 `apps/backend/src/routes/photos.py` 的 `handle_photos` 套用 action 規則之前，請求本文帶 `action` 時印一行 `legacy_action_request`（四個已知值記原值，其他記 `unknown`）。`apps/backend/tests/test_extraction_flow.py` 涵蓋 spec 情境 Log a request that carries an action 的每一列（含不帶 `action` 與本文不合格時不印）。驗證：在 devcontainer 執行 `python -m unittest tests.test_extraction_flow tests.test_routes`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.8 依設計「模板：照片函式可以呼叫任務服務，S3 權限暫時保留」與 spec「Environments are defined by shared templates」「Python self-invocation accepts qualified function ARNs」「Packaging service owns package storage access」「Test extraction infrastructure can be provisioned independently」，修改 `infra/photo-resources.yaml`：
  - **權限**：`PythonPolicy` 加 Sid `LambdaJobServiceInvoke`，Resource 是任務服務的兩個 ARN。
  - **環境變數**：`PythonFunction` 加 `JOB_SERVICE_FUNCTION_NAME: !Ref JobServiceFunction`。
  - **註解**：檔頭「只有打包服務函式有這個變數」的說法改寫。
  - **合約測試**：`infra/contract/shared/photo_resources_test.go` 的 `TestJobServiceFunctionNameOnlyOnPackager` 改成只有打包服務與照片函式有；照片函式能呼叫的對象斷言改成剛好是自己、打包服務與任務服務（spec「Test extraction infrastructure can be provisioned independently」的 Limit what the test Python role can invoke）；`S3JobStorage` 仍在。

  驗證：在 devcontainer 的 `infra/contract` 執行 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`，並執行 `cfn-lint infra/photo-resources.yaml`，全部通過。
- [ ] 1.9 [after: 1.5, 1.6, 1.7, 1.8] 依設計「Python minor，單獨演練與上線」更新版號與文件：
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

- [ ] 2.1 [after: 1.9] 在測試環境演練，做法見設計「Python minor，單獨演練與上線」。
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
- [ ] 2.2 [after: 2.1] 預覽正式環境 `prod-photo-resources` 的變更清單，做法比照 `infra/README.md` 的發版檢查清單；在 PR 合併前執行。驗證：變更只有 `PythonPolicy`、`PythonFunction` 的環境變數與三支函式的映像，沒有任何 `Replacement: True`；結果寫在本任務下方。
- [ ] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`，並依設計「把 worker 的改動獨立成一個 change」說明這個 PR 只換 worker、提交與 action 不變），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：Backend CD 建立 `backend-v2.5.0`；執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 在正式 Web 各送一篇一般任務與 AI 任務，都 `completed`。
    - 部署後到確認時：
      - 照片函式日誌群組的 `job_service_call` 沒有持續的失敗，`extraction_log_not_saved` 是 0 筆。
      - 任務服務沿用三個訊號：`job_result_ignored`（`op = "complete"`、`parser = "ai"`，且 `expired` 或 `not_processing` 加 `status = "failed"`）、`job_result_failed`、`Throttles`／`Errors`／`AsyncEventsDropped`，都沒有異常。
  - **驗證**：紀錄寫在本任務下方。

## 3. 進度記錄

- [ ] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 03 已完成：
  - 擷取 worker 經任務服務。
  - `extraction_skipped` 的新原因。
  - `job_service_call` 也出現在 Python 的日誌群組。
  - 04 要注意的事：舊的 `jobs.service.create` 與 `get` 仍在，04 移除提交後就只剩狀態查詢使用 `get`。
  - 03 的正式部署日期：04 的合併門檻（`legacy_action_request` 連續 0 筆的天數）從這天起算。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。
