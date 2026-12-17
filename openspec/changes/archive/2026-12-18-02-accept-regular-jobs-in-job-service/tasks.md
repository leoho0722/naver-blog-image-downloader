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
- [x] 1.7 [after: 1.2, 1.3, 1.5, 1.6] 依設計「Python patch，同一個 PR 先演練再上線」更新版號與文件，讓讀者知道任務服務已能接收一般任務、但還沒有呼叫者：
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

- [x] 2.1 [after: 1.7] 在測試環境演練，做法見設計「Python patch，同一個 PR 先演練再上線」。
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

  演練紀錄（2026-12-17，時間皆為 UTC；帳號 ID 以 `<ACCOUNT>`、API 主機以 `<api>` 遮蔽，預先簽名網址不記錄）：
  - 部署：Deploy Test run 50093938558（ref `feat/accept-regular-jobs-in-job-service` @`71d9aec`）成功（部署 job 6 分 7 秒），之後執行 `gh workflow disable deploy-test.yml`（狀態 `disabled_manually`）。以 `naver-test-deployer` 用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json`（與 `main` 相同）、沿用剛部署的 `PythonImageUri`（digest `sha256:4373244d…`），以 `aws cloudformation deploy --no-execute-changeset` 建立變更清單：只有 `JobServiceRole`（Modify，`Policies`）與 `JobServiceFunction`（Modify，`Environment`；`Role` 是 `ResourceAttribute` 連帶列出），兩者 `Replacement=False`、`RequiresRecreation=Never`；執行後 `UPDATE_COMPLETE`。
  - 設定確認（`naver-readonly`）：任務服務 `test-photo-resources-python-jobs` 的環境變數是 `EXTRACTION_FUNCTION_NAME`、`S3_BUCKET_NAME`，`EXTRACTION_FUNCTION_NAME` 是 `test-photo-resources-python-photo-parser`；映像 digest 與 Deploy Test 推送的 Python 映像相同。角色 `test-photo-resources-python-jobs-role` 沒有受管政策，內嵌政策四個 statement：`WriteOwnLogs`、`S3JobStorage`、`S3BucketObjectCheck`、`LambdaExtractionInvoke`（`lambda:InvokeFunction`，Resource 只有 `arn:aws:lambda:ap-northeast-1:<ACCOUNT>:function:test-photo-resources-python-photo-parser` 與加上 `:*` 的 ARN，沒有 Condition）。
  - 範圍：任務服務的 `POST /api/photos` 在 API Gateway 沒有路由（依設計 02 沒有呼叫者），演練走既有流程：一般任務經照片函式、AI 任務經 Go，兩者的進度查詢都由任務服務的 `GET /api/jobs/{job_id}` 回應。
  - (1) 任務服務的耗時：16:05–16:09 共 26 次呼叫（`Invocations` 26，與 REPORT 筆數相同），Duration 平均 66.9 ms、p95 144.4 ms、最大 154.2 ms，Max Memory Used 82 MB；冷啟動 1 次，Init Duration 2,072.38 ms（16:05:45，變更清單更新後第一次 `GET /api/jobs/{job_id}`）。Go 的 `job_service_call`：`create` ok 2 筆（185–187 ms）、`confirm_dispatch` ok 2 筆（116 ms）、`claim` ok 2 筆（101–159 ms）、`complete` queued 1 筆（29 ms）、`fail` queued 1 筆（35 ms），沒有任何一筆帶 `error_code`。
  - (2) Go 的耗時（REPORT）：提交入口冷啟動 Init Duration 355.63 ms、Duration 373.58 ms，熱呼叫 336.44 ms；worker Duration 3,861.38 ms（8 張，模型呼叫 1 次）、602.36 ms（不存在的文章，Init Duration 243.77 ms，沒有呼叫模型）；Max Memory Used 40–41 MB。
  - (3) 提交的整體耗時（Web resource timing）：一般任務冷啟動 `POST /api/photos` 5,448 ms（照片函式 Init Duration 4,512.65 ms、Duration 217.98 ms），第一次任務查詢 2,546 ms（任務服務冷啟動），約 17.1 s 後 `completed`（擷取 worker 8,695.97 ms）；一般任務熱呼叫（換一篇文章）`POST /api/photos` 291 ms，約 9.5 s 後 `completed`（worker 6,417.77 ms）；AI `POST /api/photos/agent` 1,180 ms（Go 冷啟動），約 7.3 s 後 `completed`。
  - (4) 打包的耗時：一般任務冷啟動（23 張）`POST /api/packages` 2,718 ms（打包服務 Init Duration 1,875.58 ms），約 9.8 s 後 `completed`，打包 worker 6,262.18 ms、356 MB，ZIP 23 檔、82,847,249 B；AI（8 張）`POST` 521 ms、約 3.5 s 後 `completed`，worker 542.65 ms，ZIP 8 檔、2,920,114 B；一般任務熱呼叫（14 張）`POST` 519 ms、約 3.5 s 後 `completed`，worker 1,771.57 ms，ZIP 14 檔、8,851,378 B。三個 ZIP 以 API 取到 scratchpad，`unzip` 的檔案數與 `file_count` 相同。
  - (5) Go 的錯誤日誌：沒有 `ERROR`、`panic`、`Task timed out`、`AccessDenied`；`WARN` 只有 1 筆 `parse_failed`（`article_unreadable`），是 (11) 刻意送出的不存在文章；`model_call` success 1 筆、`job_summary` 2 筆。任務服務這一側沒有 `job_result_ignored`、`job_result_failed`。
  - (6) 任務服務的錯誤日誌：錯誤 0、應用程式紀錄 0（`job_result_ignored`、`job_result_failed`、`http_route_unknown` 都是 0），觀察被丟掉的付費結果的兩個查詢都是 0 筆；`Errors`、`Throttles`、`AsyncEventsDropped` 都是 0（`naver-readonly`）。
  - (7) 打包服務的錯誤日誌：錯誤、`image_host_blocked`、`package_log_not_saved` 都是 0。
  - (8) 照片函式的錯誤日誌：Init Duration 4,512.65 ms；3 個擷取 worker Duration 8,695.97（冷）、6,417.77、6,293.02 ms，Max Memory Used 最高 787 MB；三次提交 Duration 177–218 ms；錯誤、`extraction_skipped`、`extraction_rejected`、`worker_event_ignored` 都是 0（`extraction_resources` 6 筆，3 個 worker 各 start／end）。保存的一般任務 `blog_url` 都是正規網址（手機版 `https://m.blog.naver.com/edament/224238392216` 存成 `https://blog.naver.com/edament/224238392216`），沒有 `parser` 欄位（照片函式的舊 `create`）。
  - (9) Web 的實際操作：本機預覽容器 `naver-web-test-preview`（Web 1.9.0，埠 4173，指向測試 API；本 change 沒有改 Web 的程式）以 Claude in Chrome 走一般任務（手機版網址，23 張）→ 相簿 → 全部下載、AI 解析（手機版網址，8 張）→ 相簿 → 全部下載、一般任務熱呼叫（另一篇的桌面版網址，14 張）→ 相簿 → 全部下載。下載網址在頁面內換成 `#zip-ready`，ZIP 以 API 取到 scratchpad，擁有者的下載資料夾沒有新增檔案。
  - (10) Web 的耗時（resource timing）：見 (3)、(4)；熱呼叫的任務查詢每次 80–152 ms，打包查詢 91–110 ms。
  - (11) Web 的錯誤訊息：AI 解析提交不存在的文章 `https://blog.naver.com/danharutravel/99999999999`，`POST /api/photos/agent` 202，任務查詢回 500，畫面顯示「無法讀取這篇文章，請確認網址是否正確，或稍後再試。」（Go 沒有呼叫模型）。同一個網址以一般任務提交時任務 `completed`、8 張（Naver 對不存在的文章仍回了一個頁面，照片函式照常擷取），這是 02 之前就有的擷取行為，不是這個 change 造成的。
  - (12) Web 的截圖：每一步共 21 張（含錯誤訊息放大圖），存在 scratchpad（不錄 GIF）。
  - (13) Web 的網路請求：頁面內記錄的請求：`POST <api>/api/photos` 202 與 `POST <api>/api/photos/agent` 202 都帶 `content-type` 與 `idempotency-key`（值是 UUID）；`GET <api>/api/jobs/<id>` 200（不存在的文章 500）與 `GET <api>/api/packages/<id>` 200 都帶 `Cache-Control: no-store`；`POST <api>/api/packages` 202 不帶 `Idempotency-Key`、不帶 `Cache-Control`。`read_network_requests` 只記到打包的兩筆（`POST` 202、`GET` 200）。CORS 預檢以 curl 補測：`OPTIONS` `/api/photos`、`/api/photos/agent`、`/api/packages` 都回 204，`access-control-allow-origin: http://localhost:4173`、`access-control-allow-methods: GET,POST`、`access-control-allow-headers: content-type,idempotency-key`。
  - (14) Web 的 console 訊息：10 則，都是瀏覽器擴充功能的訊息通道錯誤（`A listener indicated an asynchronous response…`），與本專案無關；沒有本頁程式的訊息。
- [x] 2.2 [after: 2.1] 預覽正式環境 `prod-photo-resources` 的變更清單，做法比照 `infra/README.md` 的發版檢查清單；在 PR 合併前執行。驗證：變更只有 `JobServiceRole` 的政策、`JobServiceFunction` 的環境變數與三支函式的映像，沒有任何 `Replacement: True`；結果寫在本任務下方。

  預覽紀錄（2026-12-17 16:12–16:13 UTC；帳號 ID 以 `<ACCOUNT>` 遮蔽）：
  - 身分：以 `naver-root` 暫時啟用 `naver-prod-deployer`（16:12:39），結束後停用；`list-access-keys` 的狀態是 `Inactive`，`aws sts get-caller-identity --profile naver-prod-deployer` 回 `InvalidClientTokenId`。
  - 做法：在分支 `feat/accept-regular-jobs-in-job-service`（`1b07683`，包含最新的 `main` `762af20`，模板與正式參數檔沒有未提交的修改）用分支的 `infra/photo-resources.yaml`、`infra/params/prod-photo-resources.json`、正式執行角色 `naver-cfn-exec-prod`，以及正式函式目前的 `PythonImageUri`（`naver-blog-image-downloader-lambda@sha256:9a15495c…`），以 `aws cloudformation deploy --no-execute-changeset` 對 `prod-photo-resources`（`UPDATE_COMPLETE`，預覽前沒有其他變更集）建立變更集 `awscli-cloudformation-package-deploy-1797523971`。
  - 結果，只有兩個資源，都是 `Modify`、`Replacement=False`、`RequiresRecreation=Never`：
    - `JobServiceFunction`：`Environment`（DirectModification），只新增 `EXTRACTION_FUNCTION_NAME = naver-blog-image-downloader`，沒有移除或改值；`Role` 是 `ResourceAttribute` 連帶列出；`Code` 前後相同。
    - `JobServiceRole`：`Policies`（DirectModification），`prod-photo-resources-python-jobs-policy` 從三個 statement（`WriteOwnLogs`、`S3JobStorage`、`S3BucketObjectCheck`）變成四個，多了 `LambdaExtractionInvoke`（`lambda:InvokeFunction`，Resource 只有 `arn:aws:lambda:ap-northeast-1:<ACCOUNT>:function:naver-blog-image-downloader` 與加上 `:*` 的 ARN，沒有 Condition），其他三個不變。
  - 三支函式的映像沒有出現在清單裡，因為依做法沿用了正式函式目前的映像；映像的更新由 Backend CD 部署 `backend-v2.4.1` 時帶入（`PythonImageUri` 參數改變，三支函式的 `Code` 跟著改，與歷次發版相同）。
  - 說明後已刪除變更集，`prod-photo-resources` 沒有剩下的變更集，stack 狀態與最後更新時間（`UPDATE_COMPLETE`，2026-12-17T13:06:12Z）都沒變。
- [x] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：
    - Backend CD 建立 `backend-v2.4.1`，Backend Go CD 建立 `backend-go-v1.0.10`。
    - 執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 用 `naver-readonly` 確認正式任務服務的 `EXTRACTION_FUNCTION_NAME` 是 `naver-blog-image-downloader`，`LambdaExtractionInvoke` 只指向它。
    - 在正式 Web 各送一篇一般任務與 AI 任務，都 `completed`。
    - 部署後到確認時，任務服務沿用三個訊號：`job_result_ignored`、`job_result_failed`，以及 `Throttles`、`Errors`、`AsyncEventsDropped` 都沒有異常；照片函式與 Go 沒有新的錯誤。
  - **驗證**：紀錄寫在本任務下方。

  部署紀錄（2026-12-17，時間皆為 UTC；帳號 ID、API 主機與 bucket 名稱遮蔽，預先簽名網址不記錄）：
  - PR #174（`feat/accept-regular-jobs-in-job-service`）：CI 全部通過；LKAIKit 結論「沒有擋合併的問題」，五項可選建議移到 #81。`/code-review high` 回報一項 important：一般任務以同一把 key 重送時，若第二次派送被確定拒絕，`reject_dispatch` 會把第一次已排進佇列的任務改成 `failed`。這是本 change spec 明文規定的行為，新路由在 02 沒有呼叫者，依合併門檻不在本 PR 修正，記在 #81（issuecomment-7812593545）並列為 04 讓路由有流量之前要處理的事項。16:22 以 squash 合併為 `4574863`。
  - 正式部署：
    - Backend Go CD（run 50100154886）16:24:35–16:25:46 部署，建立 `backend-go-v1.0.10`。
    - Backend CD（run 50100127769）16:24:49–16:29:44 部署，建立 `backend-v2.4.1`。
    - 兩者的 GitHub Release 都已建立；Web CD 只跑版號檢查（Web 版號沒變，不部署）。
  - 測試環境：執行 `gh workflow enable deploy-test.yml`（狀態回到 `active`）後，以 Deploy Test 部署 `main`（run 50102091105）：成功，建置映像 16:32:07–16:34:37、部署 16:34:42–16:39:56，測試環境回到 `main` 的程式；Deploy Test 維持啟用。
  - 設定確認（`naver-readonly`）：
    - 任務服務 `prod-photo-resources-python-jobs`（LastModified 16:27:09，`Successful`）的環境變數是 `DEBUG_MODE`、`S3_BUCKET_NAME`、`EXTRACTION_FUNCTION_NAME`，`EXTRACTION_FUNCTION_NAME` 是 `naver-blog-image-downloader`，逾時 10 秒、1024 MB。
    - 角色 `prod-photo-resources-python-jobs-role` 沒有受管政策，內嵌政策有 `WriteOwnLogs`、`S3JobStorage`、`S3BucketObjectCheck`、`LambdaExtractionInvoke`；`LambdaExtractionInvoke` 的 Resource 只有 `arn:aws:lambda:ap-northeast-1:<ACCOUNT>:function:naver-blog-image-downloader` 與加上 `:*` 的 ARN，沒有 Condition。
    - 照片函式、打包服務與任務服務的 CodeSha256 相同（`9f3a5fdf…`），`prod-photo-resources` 是 `UPDATE_COMPLETE`（16:26:38）。
  - 正式 Web 的操作（16:32–16:35）：以 Claude in Chrome 開啟正式網站（Web 1.9.0），下載網址在頁面內換成 `#zip-ready`，擁有者的下載資料夾沒有新增檔案；請求送到 `<api>`。
    - 一般任務 `66397b57`，網址 `https://m.blog.naver.com/edament/224238392216`：
      - 提交與進度：`POST /api/photos` 202，4,785 ms（照片函式冷啟動 Init Duration 3,833.37 ms、Duration 203.89 ms）；第一次 `GET /api/jobs/{job_id}` 2,394 ms（任務服務冷啟動 Init Duration 1,924.45 ms）；約 16 s 後 `completed`、23 張。
      - 保存的任務：`blog_url` 是 `https://blog.naver.com/edament/224238392216`，沒有 `parser` 欄位，期限 300 秒（照片函式的舊流程）；擷取 worker Duration 9,127.24 ms、689 MB。
      - 打包：`POST /api/packages` 2,563 ms（打包服務冷啟動 Init Duration 1,756.82 ms），約 9.6 s 後完成（worker 6,012.77 ms、350 MB）。
    - AI 任務 `e8997325`，網址 `https://m.blog.naver.com/danharutravel/224192039897`：
      - 提交與進度：`POST /api/photos/agent` 202，1,163 ms（Go 冷啟動 Init Duration 326.87 ms）；第一次輪詢就 `completed`、14 張。
      - 保存的任務：`parser` 是 `ai`，期限 480 秒，已受理、已認領。
      - 打包：`POST /api/packages` 565 ms，約 3.5 s 後完成（worker 1,132.31 ms）。
    - Web 這一側：兩個提交都帶 `content-type` 與 UUID 的 `idempotency-key`；`GET /api/jobs/{job_id}` 與 `GET /api/packages/{package_id}` 都帶 `Cache-Control: no-store`；console 沒有錯誤。
  - 模型呼叫的異常（與本 change 無關，要擁有者確認）：
    - 這篇 AI 任務的 `model_call` 是 `api_error`（HTTP 400、`invalid_request_error`、token 0），所以改用規則挑選（`job_summary` 的 `selection_source` 是 `heuristic_fallback`，`model_selected_count` 0）。
    - 為了分辨是文章的問題還是整體的問題，16:35 另送一篇 01 正式確認時模型呼叫成功的 AI 任務 `27a0eb51`（`https://m.blog.naver.com/agrippa0603/224502345639`）：同樣 HTTP 400、`invalid_request_error`，以規則挑出 4 張後 `completed`。
    - 研判與本 change 無關：
      - Go 1.0.10 相對 1.0.9 只改了測試、文件與 `VERSION`，執行的程式相同。
      - 測試環境 16:06 以同一份 Go 程式解析同一篇文章，模型呼叫成功。
      - 正式環境 13:11（01 的正式確認）模型呼叫也成功。
    - 推測是正式環境金鑰所屬的 Anthropic 帳戶這一側（例如額度或用量上限）回的 400。紀錄依設計不含錯誤文字，需要擁有者在 Anthropic Console 確認。任務照常 `completed`，只是沒有用到模型挑選。
  - 錯誤檢查（部署開始 16:24:00 到確認結束）：
    - 照片函式、Go、任務服務、打包服務的日誌群組都沒有 `ERROR`、`Traceback`、`Task timed out`、`panic`、`AccessDenied`。
    - 照片函式沒有 `extraction_rejected`、`extraction_skipped`、`worker_event_ignored`；Go 的 `WARN` 只有上面兩筆 `model_call`。
    - Go 的 `job_service_call`：`create` ok 2 筆（162–173 ms）、`confirm_dispatch` ok 2 筆（102–113 ms）、`claim` ok 2 筆（101–154 ms）、`complete` queued 2 筆（32–39 ms），沒有失敗。
    - 任務服務沒有 `http_route_unknown`、`submit_rejected`、`dispatch_failure`（新路由沒有流量，符合預期）。
  - 任務服務的三個訊號（同一段時間）：
    - `job_result_ignored` 與 `job_result_failed` 都是 0 筆（含 `op = "complete"` 的兩個查詢）。
    - `Invocations` 17（與 REPORT 筆數相同）；`Errors`、`Throttles`、`AsyncEventsDropped` 都是 0。
    - Duration 平均 71.9 ms、最大 135.9 ms，82 MB。

## 3. 進度記錄

- [x] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 02 已完成：
  - 任務服務的新能力：`parser: "regular"`、`save_extraction_log`、`POST /api/photos`、可派送照片函式。
  - 03（`03-move-extraction-worker-to-job-service`）要注意的事：
    - 派送事件只帶 `job_id`。
    - 照片函式的 `JOB_SERVICE_FUNCTION_NAME` 用 `!Ref JobServiceFunction` 不會互相依賴。
  - 04（`04-forward-photo-submissions-to-job-service`）要注意的事：新路由在 04 才有真正的流量，任務服務冷啟動的 `Duration` 要在 04 的演練記錄，超過 5 秒就在 04 調高逾時。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。

  紀錄（2026-12-17）：
  - 已在 #69 留言（issuecomment-7813137238），寫出任務服務的四項新能力、給 03 與 04 的注意事項，以及 02 實作時記下的事項。
  - 04 的段落另外寫了 `/code-review high` 的發現：重送時的確定拒絕會把已排進佇列的任務改成失敗，要在路由有流量之前處理。
  - #69 本文沒有因這一步而完成的項目，不勾選，原因寫在留言裡。
  - 以 `gh issue view 69 --comments` 確認留言已送出、內容完整。
