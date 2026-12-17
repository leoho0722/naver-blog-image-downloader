## 1. 任務服務接受一般任務（Python patch 2.4.0 → 2.4.1、Go patch 1.0.9 → 1.0.10）

- [x] 1.1 依設計「一般任務沿用 create 與 claim，parser 加上 "regular"」與 spec「The job service creates and replays submitted jobs」「The job service lets one worker claim a job」，修改任務服務的建立與認領：
  - **接受的值**：`apps/backend/src/jobs/api.py` 的 `_create` 與 `_claim` 接受 `parser` 為 `"ai"` 或 `"regular"`，其他值（含 `"Regular"`）回 `bad_request`。
  - **保存的任務沒有 `parser` 時**：`apps/backend/src/jobs/service.py` 的 `create_submission` 重送比對與 `claim` 比對，都把它當成 `"regular"`。
  - **其他規則不變**：期限、逾時訊息、其他判斷都不改。

  `apps/backend/tests/test_job_service_writes.py` 新增 spec 情境 Create a new regular job、Settle an expired regular job on replay、Claim a regular job 的每一列，並補上 Conflicting submissions 新增的一列；spec「The job service answers internal requests」的 Unrecognized requests 表，`"parser": "Regular"` 那一列也要有斷言。驗證：在 devcontainer 執行 `python -m unittest tests.test_job_service_writes`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.2 依設計「擷取 log 由任務服務代存，新增 save_extraction_log」與 spec「The job service stores the extraction log」，新增內部操作 `save_extraction_log`：
  - **操作名稱**：`apps/backend/src/data_models.py` 的 `JobServiceOperation` 加 `SAVE_EXTRACTION_LOG`。
  - **欄位檢查**：在 `apps/backend/src/jobs/api.py`，`claim_token` 是小寫 UUID、`logs` 是 JSON 陣列，不合格回 `bad_request` 且不讀寫 S3。
  - **規則**：放在 `apps/backend/src/jobs/service.py`，沿用 `jobs.repository.write_extraction_log`，任務文件不變。
  - **不印的紀錄**：這個操作的錯誤不印 `job_result_ignored` 與 `job_result_failed`，兩者只屬於 `complete`、`fail`。

  `test_job_service_writes.py` 涵蓋 spec 範例 Log saving outcomes 的每一列、Replace an earlier log 情境，以及 Unrecognized requests 表的三列 `save_extraction_log`。驗證：在 devcontainer 執行 `python -m unittest tests.test_job_service_writes tests.test_job_service`，全部通過。
- [x] 1.3 [after: 1.1, 1.2] 依設計「共用範例加入一般任務，Go 測試列名略過它不送的範例」與 spec「Job service operations have shared examples」「The Go backend reaches jobs only through the job service」，讓共用範例涵蓋一般任務與 `save_extraction_log`：
  - **共用範例**：`contracts/job/operations.json` 新增設計列出的九個範例，數值取 spec 的範例表。
  - **共用範例的說明**：`contracts/job/README.md` 寫出新操作與 Go 的略過清單，並補上 #70 交接第 4 點的內部 API 相容規則：
    - **約束的對象**：跨發版線的呼叫者，目前只有 Go。Python 的 `jobs.client` 和任務服務用同一個映像、一起部署，不受這組規則限制。
    - **對 Go 是破壞性變更**（要先讓 Go 認得，再讓任務服務送出）：
      - 新的錯誤代號（Go 當成 `unknown_error_code`）。
      - 新的 `next` 值，或 `conflict` 的 `field` 出現新的值（`malformed_response`）。
      - 任務文件的 `status` 出現新的值；`job_id`、`status`、`blog_url`、`created_at`、`parser`、`expires_at` 缺少、是 `null` 或改了型別（`malformed_response`）。
      - 既有操作新增必填的請求欄位。
    - **不是破壞性變更**：回應多出 Go 不讀的欄位（Go 忽略）；新增操作；任務服務接受更多請求欄位值（例如 `parser: "regular"`）。
    - 既有操作的回應形狀要改時，比照 `get` 開新操作；加入新的錯誤代號之前，先決定 Go 要不要依 `retryable` 分流（現在 Go 不看 `retryable`）。
    - 02 不新增錯誤代號，對 Go 完全相容。
  - **Python 範例測試**：`apps/backend/tests/test_job_operation_contracts.py` 要求 `save_extraction_log` 至少一個範例。
  - **Go 測試**：`apps/backend-go/job_service_client_test.go` 新增 `examplesNotSentByGoClient`，列出九個範例名稱。名稱不在檔案裡時測試失敗；範例既沒有預期結果、也不在清單裡時，照舊失敗並列出名稱。
  - **Go 版號與文件**：`apps/backend-go/VERSION` 改成 1.0.10；`apps/backend-go/CLAUDE.md` 的「新增或改動操作時」補上略過清單的規則。

  驗證：
  - 在 devcontainer 執行 `python -m unittest tests.test_job_operation_contracts`。
  - 在 `apps/backend-go` 執行 `gofmt -l .`（沒有輸出）、`go vet ./...`、`go test -race -count=1 ./...`。
  - 暫時刪掉清單中的一個名稱，確認 Go 測試失敗並列出它（確認後還原）。
- [x] 1.4 依設計「派送擷取 worker：事件只帶 job_id，不呼叫 confirm_dispatch」的呼叫失敗分類與派送方式，修改 `apps/backend/src/workers.py`：
  - **分類**：`data_models.CallFailureKind` 與 `workers.ServiceCallFailure`（`kind`、`error_code`、`error_http_status`、`is_definite_rejection`）；`ServiceThrottledError`、`ServiceInvocationError` 改成它的子類別。
  - **`invoke_sync`**：逾時、連線錯誤與其他 AWS 錯誤包成 `ServiceCallFailure`，`kind` 依設計的表；成功與既有兩種例外的行為不變。
  - **新增 `invoke_async_by_name(function_name, payload, *, max_attempts=1, connect_timeout_seconds=2, read_timeout_seconds=3)`**：以 `InvocationType: "Event"` 呼叫，client 設定 `retries={"total_max_attempts": max_attempts, "mode": "standard"}` 與兩個逾時；202 視為成功，其他狀態碼是 `malformed_response`，其他失敗依設計的表分類。
  - **邊界測試**：`tests/test_architecture_boundaries.py` 改成 `workers.py` 可以匯入 `botocore.config` 與 `botocore.exceptions`。

  `apps/backend/tests/test_workers.py` 涵蓋：
  - 每一種 `kind` 各一個例子，含 `TooManyRequestsException`、讀取逾時、連線錯誤、`FunctionError`、`[]`、非 202 狀態碼。
  - `is_definite_rejection`：400、403、404、413 為真；429、409、500、逾時為假。
  - client 設定（預設只呼叫一次；`max_attempts=2` 時設定兩次）。
  - 既有攔截 `ServiceThrottledError`、`ServiceInvocationError` 的測試不改也通過。

  驗證：在 devcontainer 執行 `python -m unittest tests.test_workers tests.test_architecture_boundaries tests.test_packager_service`，全部通過。
- [x] 1.5 [after: 1.1, 1.4] 依設計「任務服務的提交入口比照 Go 的請求規則，但不共用請求案例檔」「紀錄沿用 Go 的事件名稱與欄位」與 spec「The job service accepts regular job submissions」「The job service answers the job status route」「The job service answers internal requests」，讓任務服務回應 `POST /api/photos`：
  - **路由**：`apps/backend/src/routes/jobs.py` 的 `_ROUTES` 加 `"POST /api/photos"`，一項寫在一行、值是函式名稱，讓 `infra/contract/platform/route_tables_test.go` 讀得懂。
  - **流程**：新增 `apps/backend/src/jobs/submission.py` 的 `submit_regular_job(job_id, blog_url) -> RegularJobSubmission`，照設計經 `jobs.api.handle_request` 呼叫 `create` 與 `reject_dispatch`、以 `workers.invoke_async_by_name` 派送，回傳具型別的結果。
  - **處理函式**：
    - 依 spec 的順序檢查請求。
    - 呼叫 `submit_regular_job`，依結果回應，並印 `submit_rejected`、`dispatch_failure`。
    - 不直接呼叫 `jobs.api`、`jobs.service` 或 `workers`。
  - **邊界測試**：`tests/test_architecture_boundaries.py` 新增「`jobs.api` 的匯入鏈不含 `jobs.submission`」。
  - **入口說明**：`apps/backend/src/job_service_app.py` 的 docstring 更新兩條路由與派送。
  - **測試接線**：
    - `apps/backend/tests/flow_wiring.py` 設定 `EXTRACTION_FUNCTION_NAME` 為照片函式替身的名稱。
    - `flow_fakes.py` 的 `FakeLambda` 能安排下一次 `Event` 呼叫回指定的 AWS 錯誤或逾時；`tests/test_flow_fakes_lambda.py` 補上這個能力的測試。

  新增 `apps/backend/tests/test_regular_job_submission.py`，涵蓋 spec 的 Accept a new regular submission、Rejected submission requests、Repeated submissions、Dispatch outcomes、Rejection reasons 每一列，以及 Stop before creating a job when the worker is not configured；`tests/test_resource_routes.py` 的未知路由測試改用另一個 `routeKey`。驗證：在 devcontainer 執行完整的 `python -m unittest`，包含 `test_architecture_boundaries`（任務服務的匯入鏈仍不含 `extraction`、`packager`、`playwright`）與 `test_route_table_template`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.6 依設計「任務服務以照片函式的名稱授權與設定，不用 Ref 或 GetAtt」與 spec「Python self-invocation accepts qualified function ARNs」，修改 `infra/photo-resources.yaml`：
  - **角色**：`JobServiceRole` 加 Sid `LambdaExtractionInvoke`，Resource 是照片函式的兩個 ARN，以 `PythonFunctionName` 或 `${AWS::StackName}-python-photo-parser` 組成。
  - **環境變數**：`JobServiceFunction` 加 `EXTRACTION_FUNCTION_NAME`，值用同一個 `!If`。
  - **註解**：角色與函式上方的「不能呼叫任何 Lambda 函式」改寫。
  - **合約測試**：`infra/contract/shared/photo_resources_test.go` 的 `TestJobServiceRoleCannotInvokeAnyFunction` 改成 spec 情境 Let the job service invoke only the extraction worker（兩個參數檔，且不能用 `Ref`、`GetAtt` 指向 `PythonFunction`），`TestJobServiceRoleInlinePolicy` 的 statement 數改成 4，`TestJobServiceFunctionSettings` 檢查 `EXTRACTION_FUNCTION_NAME`。

  驗證：在 devcontainer 的 `infra/contract` 執行 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`，並執行 `cfn-lint infra/photo-resources.yaml`，全部通過。
- [ ] 1.7 [after: 1.2, 1.3, 1.5, 1.6] 依設計「Python patch，同一個 PR 先演練再上線」更新版號與文件，讓讀者知道任務服務已能接收一般任務、但還沒有呼叫者：
  - **版號**：在 `apps/backend` 執行 `uv version --bump patch`，得到 2.4.1。
  - **`apps/backend/CLAUDE.md`**：
    - 任務服務的操作清單（九個）、`save_extraction_log`、`POST /api/photos` 的請求規則與紀錄、`invoke_async_by_name`、`EXTRACTION_FUNCTION_NAME`。
    - 「#69 要另外處理的五件事」標出前三件已完成。
    - 路由表與允許清單的說明。
  - **其他文件**：`apps/backend/README.md` 的任務服務段落；`infra/README.md` 的任務服務權限說明。

  驗證：
  - 在 devcontainer 執行 `uv sync --locked` 與 `python -m unittest tests.test_build_config_versions`，都通過。
  - 內容審閱：文件提到的函式、環境變數、Sid 與事件名稱，和 1.1–1.6 完成後的程式一致。

## 2. 演練與上線

- [ ] 2.1 [after: 1.7] 在測試環境演練，做法見設計「Python patch，同一個 PR 先演練再上線」。
  - **部署**：
    - 以 Deploy Test 部署分支（建置並推送映像；模板仍取自 `main`），執行 `gh workflow disable deploy-test.yml`。
    - 以 `naver-test-deployer` 用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單，`PythonImageUri` 沿用剛部署的值（做法見 `infra/README.md` 的「本機部署測試環境」），說明後執行。
  - **設定確認**：用 `naver-readonly` 讀測試環境任務服務的函式設定與角色政策，確認以下兩項，紀錄中的 ARN 與帳號 ID 都遮蔽：
    - `EXTRACTION_FUNCTION_NAME` 是 `test-photo-resources-python-photo-parser`。
    - `LambdaExtractionInvoke` 只指向它。
  - **既有流程**：用 Claude in Chrome 操作本機 Web 開發伺服器（指向測試 API），各跑一次一般任務與 AI 解析、相簿、全部下載（ZIP 只存到 scratchpad）。
  - **紀錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在本任務下方。

  驗證：
  - 測試環境的變更清單只有 `JobServiceRole`（Modify）與 `JobServiceFunction`（Modify），沒有 `Replacement: True`。
  - 兩種任務都 `completed`，打包完成。
  - 照片函式、任務服務、Go、打包服務都沒有新的錯誤。
  - 任務服務沒有 `http_route_unknown`。
- [ ] 2.2 [after: 2.1] 預覽正式環境 `prod-photo-resources` 的變更清單，做法比照 `infra/README.md` 的發版檢查清單；在 PR 合併前執行。驗證：變更只有 `JobServiceRole` 的政策、`JobServiceFunction` 的環境變數與三支函式的映像，沒有任何 `Replacement: True`；結果寫在本任務下方。
- [ ] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：
    - Backend CD 建立 `backend-v2.4.1`，Backend Go CD 建立 `backend-go-v1.0.10`。
    - 執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 用 `naver-readonly` 確認正式任務服務的 `EXTRACTION_FUNCTION_NAME` 是 `naver-blog-image-downloader`，`LambdaExtractionInvoke` 只指向它。
    - 在正式 Web 各送一篇一般任務與 AI 任務，都 `completed`。
    - 部署後到確認時，任務服務沿用三個訊號：`job_result_ignored`、`job_result_failed`，以及 `Throttles`、`Errors`、`AsyncEventsDropped` 都沒有異常；照片函式與 Go 沒有新的錯誤。
  - **驗證**：紀錄寫在本任務下方。

## 3. 進度記錄

- [ ] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 02 已完成：
  - 任務服務的新能力：`parser: "regular"`、`save_extraction_log`、`POST /api/photos`、可派送照片函式。
  - 03（`03-move-extraction-worker-to-job-service`）要注意的事：
    - 派送事件只帶 `job_id`。
    - 照片函式的 `JOB_SERVICE_FUNCTION_NAME` 用 `!Ref JobServiceFunction` 不會互相依賴。
  - 04（`04-forward-photo-submissions-to-job-service`）要注意的事：新路由在 04 才有真正的流量，任務服務冷啟動的 `Duration` 要在 04 的演練記錄，超過 5 秒就在 04 調高逾時。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。
