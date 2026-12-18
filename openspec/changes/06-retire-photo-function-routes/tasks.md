## 1. 收掉照片函式的路由與 #67 的過渡結構（Python patch 3.0.1 → 3.0.2）

- [ ] 1.1 依設計「照片函式只把 worker 事件交給 workers.dispatch，其他事件一律忽略」的 #116 部分與「回應模組併回路由模組，未知路由改用 router 的同一個函式」，修改 `apps/backend/src/router.py`：
  - **`extract_route_info`**：`event`、`requestContext`、`http` 任何一層不是 dict 時回 `("", "")`；`rawPath` 不是字串時路徑是 `""`；`method` 不是字串時方法是 `""`。stage 前綴的處理不變。
  - **新增 `answer_by_route_key(event, context, route_table)`**：行為照設計的 Implementation Contract。
  - **兩個路由模組**：`routes.jobs.handle_http_event` 與 `routes.packages.handle_http_event` 改成呼叫它，刪除各自那份相同的未知路由處理。
  - **測試**：在 `tests/test_http_helpers.py` 新增：
    - `extract_route_info` 收到字串 `"requestContext http"`、`{"requestContext": "http"}`、`{"requestContext": {"http": "GET"}}`、`None`、`[]` 都回 `("", "")` 且不拋錯。
    - `answer_by_route_key` 的找到、`routeKey` 不是字串、不在表中三種情況。

  驗證：
  - 新的 `extract_route_info` 測試在改程式前失敗（`AttributeError` 或 `TypeError`），改後通過；改程式前的失敗訊息記在本任務下方。
  - `tests/test_resource_routes.py` 既有的未知路由情境不改也通過。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。
- [ ] 1.2 [after: 1.1] 依設計「打包路由直接呼叫打包規則，打包服務忽略內部請求」與 spec「The packaging service answers the package routes」「The packaging service reads jobs only through the job service」，先把測試改成經路由，再讓路由直接呼叫打包規則：
  - **測試先改**：`tests/test_packager_service.py` 中送 `{"op": "request_package", ...}`、`{"op": "get_package", ...}` 的情境（成功、快取、失敗的打包、錯誤代號表、任務服務忙碌、不攔截的例外），改成經 `POST /api/packages`、`GET /api/packages/{package_id}` 驗證 spec 範例表的狀態碼與內容。內容與 `tests/test_resource_routes.py` 既有的情境完全重複的，刪除重複的一份。這一步完成時，程式還沒改，測試要全部通過。
  - **程式再改**：`routes.packages` 直接呼叫 `packager.service.request_package` 與 `packager.service.get_status`，依設計的對照表把例外轉成回應；原 `routes.package_responses` 的回應組裝併入 `routes.packages`，刪除 `routes/package_responses.py`。
  - **紀錄**：任務資料格式錯誤與任務服務被節流時印的 `debug_print` 照搬，不新增紀錄事件。

  驗證：
  - 改程式前後，打包路由的測試全部通過，且回應內容一字不差。
  - spec「The packaging service answers the package routes」範例表的每一列都有測試，包括新寫明訊息的三列（400 的照片選擇格式錯誤、500 的 AI 任務資料格式錯誤、404 的打包任務不存在）。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。
- [ ] 1.3 [after: 1.2] 依設計「打包路由直接呼叫打包規則，打包服務忽略內部請求」與 spec「The packaging service serves only package routes and package workers」「Packaging service answers internal requests」（REMOVED）「The packaging service keeps collected log entries only for the current invocation」「Packaging service loads no extraction code」：
  - **入口**：`packager_app.lambda_handler` 的第四個分支改成印 `{"event": "event_ignored", "reason": "unsupported_event"}`、回傳 `None`；更新檔頭與函式註解。
  - **刪除**：`apps/backend/src/packager/api.py`；`data_models.PackagerOperation`、`PackagerErrorCode`（先搜尋 `src` 與 `tests` 確認沒有其他使用者）。
  - **測試**：
    - `tests/test_packager_service.py` 的「無法辨識的請求」改成驗證 spec 範例表四種事件被忽略，不讀寫 S3、不呼叫函式。
    - `tests/test_invocation_log_scope.py` 的打包服務情境照 spec 新的範例表改寫（含 `{"op": "get_package", ...}` 留下 `event_ignored`，下一次呼叫的紀錄沒有它）。
    - `tests/test_flow_fakes_lambda.py`、`tests/test_job_service_packaging.py`、`tests/test_workers.py` 等其他送內部打包請求的地方改用路由。
    - `tests/test_architecture_boundaries.py` 的打包服務匯入鏈只允許 `routes` 與 `routes.packages`。

  驗證：
  - 在 `apps/backend` 搜尋 `request_package"`、`get_package"`、`packager.api`、`package_responses`，只剩 spec 情境用到的測試事件。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。
- [ ] 1.4 [after: 1.3] 依設計「回應模組併回路由模組，未知路由改用 router 的同一個函式」與 spec「The job service loads only job code」：
  - **合併**：`routes.job_responses.job_status_response` 併入 `routes.jobs`，刪除 `routes/job_responses.py`；改寫提到它的註解（`job_service_app.py`、`routes/jobs.py` 的檔頭）。
  - **註解**（#81 第 6 條）：`job_service_app.py` 的模組說明、`routes/jobs.py` 的模組說明（`POST /api/photos` 那一項）與 `jobs/__init__.py` 的模組說明，不再寫「照片函式把收到的事件原樣轉來」，改成 API Gateway 直接送來（平台 1.3.1 起）。`job_service_app.py` 說明派送擷取 worker 的句子（非同步呼叫照片函式）照舊。
  - **測試**：改用 `routes.jobs` 的匯入；`tests/test_architecture_boundaries.py` 的任務服務匯入鏈只允許 `routes` 與 `routes.jobs`。

  驗證：
  - 暫時在 `routes/jobs.py` 加一行 `import routes.packages`，確認邊界測試失敗（確認後移除），失敗的測試名稱與訊息記在本任務下方。
  - 在 `apps/backend/src/job_service_app.py`、`apps/backend/src/routes/jobs.py`、`apps/backend/src/jobs/__init__.py` 搜尋「轉送」「轉來」「轉到」，沒有描述照片函式轉送提交的句子。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。
- [ ] 1.5 [after: 1.4] 依設計「照片函式只把 worker 事件交給 workers.dispatch，其他事件一律忽略」與 spec「The photo function runs only the extraction worker」「The photo function forwards regular job submissions to the job service」（REMOVED）「The photo function keeps collected log entries only for the current invocation」「API routes reject malformed request bodies」「The What's New endpoint is retired」「Debug output does not record request contents」「Extraction worker publishes the job result」：
  - **入口**：`app.lambda_handler` 照設計的 Implementation Contract 改寫，更新檔頭與函式註解：
    - 清空紀錄後先以 `helper.debug_print(_describe_event(event))` 記一行摘要，再分流（3.0.1 的行為保留）。
    - `_describe_event` 判斷 HTTP 事件改用 `app.py` 自己的檢查（事件、`requestContext`、`http` 三層都是 dict），不再匯入 `router`；摘要的文字一字不變，`_describe_event` 註解裡提到 #116「留到 change 06 處理」的句子一併改寫。
    - `workers.py` 的 `_serialize_sync_payload` 說明不再寫「照片函式把收到的整個 API Gateway 事件原樣轉給任務服務」（#81 第 6 條），改寫成目前會經過它的同步呼叫。
  - **刪除**：
    - `apps/backend/src/routes/photos.py`。
    - `router.route`、`router.find_handler` 與登記表。
    - `app.py` 的路由查找與 CORS preflight 分支。
    - `apps/backend/tests/test_photo_submission_forward.py`。
  - **測試**：
    - 新增 `tests/test_photo_function_entry.py`，涵蓋 spec 的三個情境：五種事件被忽略，不呼叫 S3 與函式；worker 事件照常認領與寫回；不印 `event_ignored`。
    - `tests/test_invocation_log_scope.py` 的照片函式情境照 spec 新的範例表改寫（摘要加 `event_ignored`），不再需要 `flow_wiring.stand_in_for_job_service_http_events`。
    - `tests/test_debug_output_scope.py`：
      - `RequestContentsTest` 經照片函式送 `POST /api/photos` 的測試改成直接送給任務服務入口（`job_service_app.lambda_handler`），照 spec「Debug output does not record request contents」範例表的第一列。
      - 新增範例表的第二列：同一個帶標記的事件送給照片函式，回 `None`、印一行 `event_ignored`，標準輸出與收集的紀錄都不含帳號 ID、IP、標頭標記與本文標記。
      - `EventSummaryTest` 的 HTTP 那一列不再需要 `stand_in_for_job_service_http_events`；`DescribeEventSafetyTest` 不改也通過。
    - `tests/flow_wiring.py` 的 `stand_in_for_job_service_http_events`：上面兩個測試檔改完後若沒有其他使用者就刪除，連同只為它寫的註解。
    - `tests/test_architecture_boundaries.py` 新增照片函式入口的匯入鏈檢查：不含 `router`、`routes` 底下任何模組、`request_body`、`response_builder`、`storage`、`jobs.service`、`jobs.repository`、`packager` 底下任何模組，違反時列出模組。
    - `tests/flow_wiring.py` 若仍設定 `PACKAGER_FUNCTION_NAME` 環境變數就移除（登記打包服務替身用的名稱常數保留）。
    - `tests/flow_wiring.py` 的 `Backend.run_dispatched_workers` 與 `photo_function_calls` 都把舊的自呼叫 ARN（`flow_fakes.INVOKED_FUNCTION_ARN`）當成照片函式：收回 `LambdaSelfInvoke` 之後兩處一起拿掉這個 ARN，只留 `EXTRACTION_FUNCTION_NAME`（change 04 的審查建議；兩處的註解都寫了這件事），改完後確認沒有測試再以這個 ARN 派送照片函式。
    - `tests/test_routes.py`：What's New 的測試照 spec「The What's New endpoint is retired」的範例表改寫（任務服務與打包服務回 404 並印 `http_route_unknown`，照片函式回 `None` 並印 `event_ignored`）；讀 `@route` 登記表的測試隨 `router.route` 一起刪除或改寫。
    - 擷取 worker 的既有測試（`tests/test_extraction_flow.py`、`tests/test_extraction_deadline.py`）不改也通過，確認「Extraction worker publishes the job result」的行為沒有變。

  驗證：
  - 新的入口測試在改程式前失敗（字串事件拋錯、HTTP 事件被轉送），改後通過；改程式前的失敗訊息記在本任務下方。
  - 暫時在 `app.py` 加一行 `import storage`，確認邊界測試失敗（確認後移除），失敗的測試名稱與訊息記在本任務下方。
  - `apps/backend/src` 搜尋 `PACKAGER_FUNCTION_NAME`、`find_handler`、`routes.photos` 沒有結果；`apps/backend/tests` 搜尋 `stand_in_for_job_service_http_events`，只剩仍有使用者時的定義與呼叫。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。
- [ ] 1.6 [after: 1.5] 依設計「模板收回照片函式的權限、S3 設定與匯出」與 spec「Environments are defined by shared templates」「Python self-invocation accepts qualified function ARNs」「Packaging service owns package storage access」「Service routes in the API template have handlers in the service route tables」「Test extraction infrastructure can be provisioned independently」：
  - **模板** `infra/photo-resources.yaml`：
    - `PythonPolicy` 只留 `LambdaJobServiceInvoke`。
    - `PythonFunction` 只留 `DEBUG_MODE` 與 `JOB_SERVICE_FUNCTION_NAME`。
    - 刪除輸出 `PythonFunctionArn`。
    - 更新 `PythonPolicyName` 參數、兩個匯出與測試環境 `FunctionDescription` 的說明。
    - 改寫提到照片函式讀寫 `jobs/`、自呼叫、呼叫打包服務的註解。
  - **合約測試** `infra/contract/shared/photo_resources_test.go`：照設計逐項修改；照片函式政策的檢查要能抓到多出任何 S3 動作或多出任何可呼叫的函式。
  - **其他**：搜尋 `apps/backend/tests` 與 `infra/contract` 中讀取照片函式 `S3_BUCKET_NAME`、`PythonFunctionArn` 輸出的檢查，一併改成新的預期。

  驗證：
  - 暫時在 `PythonPolicy` 加回 `S3BucketObjectCheck`，確認合約測試失敗（確認後移除），失敗的測試名稱與訊息記在本任務下方。
  - 在 devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./...` 通過，並對 `infra/photo-resources.yaml` 跑 `cfn-lint` 沒有錯誤。
  - 在 devcontainer 執行完整的 `python -m unittest` 通過。
- [ ] 1.7 [after: 1.6] 依設計「版號、回復與文件」：
  - **版號**：在 `apps/backend` 執行 `uv version --bump patch`，得到 3.0.2。
  - **`apps/backend/CLAUDE.md`**：
    - 照片函式只跑擷取 worker 與 `event_ignored`。
    - 打包路由直接呼叫打包規則；設計的「路由呼叫規則的統一原則」連同不變條件與移除條件寫進「模組依賴方向」。
    - `router.answer_by_route_key`。
    - 已刪除的模組。
    - 「#69 要另外處理的事」全部標成已完成。
    - 「路由分派流程」「新增路由方式」「服務入口的事件分流」「API Routes」「圖片打包流程」等段落不再描述 `@route` 登記表、照片函式的路由查找與轉送、`packager.api.handle_request`。
  - **`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`**：照片函式的環境變數（不再有 `S3_BUCKET_NAME`、`PACKAGER_FUNCTION_NAME`）與入口說明，三份內容一致。
  - **`infra/README.md`**：
    - 照片函式的權限；匯出表刪除 `<環境>-PythonFunctionArn` 那一列；`infra/contract/shared` 那一列的輸出改成只有 `PackagerFunctionArn` 與 `JobServiceFunctionArn`。
    - 「回復的下限」加上平台不能低於 `platform-v1.3.1`、回到 04 之前的三步順序，以及 Python 映像不能低於 `backend-v2.5.0` 的另一個理由（照片函式沒有 `jobs/*` 權限）。
  - **#81 留給 06 的說明修正**：
    - 寫死「目前正式是 `backend-v3.0.1`」或「目前是 `backend-v3.0.1`」的地方（`apps/backend/CLAUDE.md`、`infra/README.md` 的「三條發版線的部署順序」與「API Gateway 改接任務服務的部署」、`apps/backend/README.md` 與兩份 docs README 的 05 部署說明），改成只寫前提「後端 3.0.0 以後」或「合併當時正式是 `backend-v3.0.1`」（第 3 條）。
    - 任務服務被節流時 503 的完整說明只留在 `infra/README.md` 的「API Gateway 改接任務服務的部署」；`infra/README.md` 的路由說明、`apps/backend/CLAUDE.md` 開頭與「API Routes」表下方的說明改成一句摘要加章節名稱（第 9 條）。

  驗證：
  - 在 devcontainer 執行 `uv sync --locked` 與 `python -m unittest discover -s tests -p test_build_config_versions.py` 通過。
  - 在 `apps/backend/CLAUDE.md`、`apps/backend/README.md`、兩份 docs README、`infra/README.md` 搜尋 `目前正式是`、`backend-v3.0.1`、`Service Unavailable`、`PythonFunctionArn`、`routes.photos`、`find_handler`、`packager.api`：沒有把 `backend-v3.0.1` 寫成目前正式版本的句子；`Service Unavailable` 的完整說明只在「API Gateway 改接任務服務的部署」；`PythonFunctionArn` 只出現在描述歷史、回復與 05 部署的句子。
  - 內容審閱：文件提到的模組、事件、權限與 1.1～1.6 完成後的程式和模板一致。

## 2. 演練與上線

- [ ] 2.1 [after: 1.7] 在測試環境演練，做法見設計「演練與上線」。
  - **前提**：`test-api-gateway` 已由 Deploy Test run 50351609228 套用平台 1.3.1（05 的 2.1 演練）；仍以 `aws cloudformation list-imports --export-name test-PythonFunctionArn` 確認沒有匯入方。
  - **部署**：
    - 以 Deploy Test 部署分支（建置並推送映像；模板仍取自 `main`），結束後執行 `gh workflow disable deploy-test.yml`。
    - 以 `naver-test-deployer` 用分支上的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更清單，`PythonImageUri` 沿用剛部署的值（做法見 `infra/README.md` 的「本機部署測試環境」），說明後執行。
  - **操作**：
    - 用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成一般任務與 AI 任務、相簿、全部下載（ZIP 只存到 scratchpad），以及一篇不存在的文章。
    - 以測試部署者 profile 直接呼叫照片函式三種事件與打包服務的 `{"op": "get_package", "package_id": "p1"}`。
  - **紀錄**：
    - 比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在本任務下方。
    - 照片函式的 Init Duration 與 Max Memory Used 和 05 演練的數字並列。
  - **遮蔽**：紀錄中的帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。

  驗證：
  - 測試環境的變更清單只有 `PythonPolicy`（Modify）、`PythonFunction`（Modify）與輸出 `PythonFunctionArn` 的移除，沒有 `Replacement: True`。
  - 兩種任務都 `completed`、打包完成。
  - 直接呼叫的四個事件都回 `null`，各留一行 `event_ignored`，沒有錯誤。
  - 照片函式日誌群組沒有 `AccessDenied` 與錯誤。
  - 任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。
- [ ] 2.2 [after: 2.1] 依設計「演練與上線」的合併前確認，在 PR 合併前完成兩項確認，結果寫在本任務下方，帳號 ID 遮蔽。
  - **05 已上線**：
    - 以 `naver-readonly` 執行 `aws cloudformation list-imports --export-name prod-PythonFunctionArn`，確認沒有匯入方。
    - 以 `gh` 確認 `platform-v1.3.1` 的 tag（05 封存時已確認指向 `7c29274`）與它的 Platform CD run 50351622673 成功（第 2 次執行）。
  - **預覽變更清單**：比照 `infra/README.md` 的發版檢查清單，預覽 `prod-photo-resources` 的變更清單。

  驗證：
  - 兩項確認都成立。
  - 變更清單只有 `PythonPolicy`（Modify）、`PythonFunction`（Modify）與輸出 `PythonFunctionArn` 的移除，沒有 `Replacement: True`。
- [ ] 2.3 [after: 2.2] 開 PR（本文寫 `Closes #116` 與 `Refs #69`），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：確認 Backend CD 建立 `backend-v3.0.2` 並部署成功。
  - **正式確認**：做法見設計「演練與上線」的上線後確認，正式送一篇一般任務與一篇 AI 任務，各打包一次。

  驗證：
  - 兩種任務都完成、打包完成。
  - 照片函式日誌群組沒有 `AccessDenied`、`event_ignored` 與錯誤。
  - 任務服務沒有錯誤，兩個 Logs Insights 查詢都是 0 筆。
  - 三支函式的 `Errors`、`Throttles` 與任務服務的 `AsyncEventsDropped` 沒有異常。

## 3. 進度記錄

- [ ] 3.1 [after: 2.3] 依設計「記錄 get 操作的呼叫者」「開 issue 移除過渡用的舊任務分支」與 roadmap 進度記在 issue 樹的做法：
  - **`get` 的呼叫者**：在 `apps/backend/src`、`apps/backend-go`、`apps/web/src` 搜尋送出 `get` 操作的程式；沒有呼叫者時開新 issue「移除任務服務沒有呼叫者的 get 操作」，本文引用 #69 的交接與搜尋結果。
  - **過渡分支**：開新 issue「移除 03、04 之前任務的過渡分支」，本文列出設計中的兩段分支、刪除條件（04 在正式環境上線超過 1 天）、要一起改的共用範例，以及 Web 兩個檔案的過時註解（下一次 Web 發版時改）。
  - **#69**：留言寫出 06 已完成、`get` 的呼叫者與新 issue 編號；勾選本文的完成項目後關閉 #69。
  - **#75**：更新步驟表，C 標成完成。
  - **#116**：確認已由 PR 關閉。

  驗證：
  - #69 已關閉，留言與 #75 的步驟表都已更新。
  - `get` 沒有呼叫者時，新 issue 已建立。
  - 過渡分支的 issue 已建立，本文有刪除條件與 Web 的兩個檔案。
