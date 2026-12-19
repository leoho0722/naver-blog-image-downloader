## 1. 收掉照片函式的路由與 #67 的過渡結構（Python patch 3.0.1 → 3.0.2）

- [x] 1.1 依設計「照片函式只把 worker 事件交給 workers.dispatch，其他事件一律忽略」的 #116 部分與「回應模組併回路由模組，未知路由改用 router 的同一個函式」，修改 `apps/backend/src/router.py`：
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

  結果（2026-12-19，devcontainer）：
  - 改程式前：`tests/test_http_helpers.py` 換回原本的 `router.py` 時，整個模組因為沒有 `answer_by_route_key` 而無法匯入，這不算測試真的失敗。所以只把新的 `answer_by_route_key` 加到原本的 `router.py`，留著原本的 `extract_route_info` 再跑：28 個測試中 1 個失敗、9 個錯誤。
    - `ExtractRouteInfoTests` 的四種不是 dict 的事件拋出 `AttributeError: 'str' object has no attribute 'get'` 與 `TypeError: argument of type 'NoneType' is not iterable`、`TypeError: string indices must be integers, not 'str'`。
    - `rawPath` 是 123 拋出 `AttributeError: 'int' object has no attribute 'startswith'`。
    - `method` 是 `None` 時回 `('/api/jobs/abc', None)`，不是 `('/api/jobs/abc', '')`。
    - `AnswerByRouteKeyTests` 的四種形狀不對的事件同樣拋錯。
  - 改程式後：新的測試全部通過；`tests/test_resource_routes.py` 沒有修改，也通過。
  - `router.py` 現在匯入 `response_builder`（替兩個服務回 404），所以 `tests/test_architecture_boundaries.py` 的 `RESPONSE_BUILDER_ENTRY_FILES` 加上 `router.py`，並改寫允許名單的說明與違規訊息。1.5 刪掉 `app.py` 的路由程式時，再把 `app.py` 從這份名單拿掉。
  - 完整單元測試 770 個通過，`ruff check` 與 `ruff format --check` 都通過。
- [x] 1.2 [after: 1.1] 依設計「打包路由直接呼叫打包規則，打包服務忽略內部請求」與 spec「The packaging service answers the package routes」「The packaging service reads jobs only through the job service」，先把測試改成經路由，再讓路由直接呼叫打包規則：
  - **測試先改**：`tests/test_packager_service.py` 中送 `{"op": "request_package", ...}`、`{"op": "get_package", ...}` 的情境（成功、快取、失敗的打包、錯誤代號表、任務服務忙碌、不攔截的例外），改成經 `POST /api/packages`、`GET /api/packages/{package_id}` 驗證 spec 範例表的狀態碼與內容。內容與 `tests/test_resource_routes.py` 既有的情境完全重複的，刪除重複的一份。這一步完成時，程式還沒改，測試要全部通過。
  - **程式再改**：`routes.packages` 直接呼叫 `packager.service.request_package` 與 `packager.service.get_status`，依設計的對照表把例外轉成回應；原 `routes.package_responses` 的回應組裝併入 `routes.packages`，刪除 `routes/package_responses.py`。
  - **紀錄**：任務資料格式錯誤與任務服務被節流時印的 `debug_print` 照搬，不新增紀錄事件。

  驗證：
  - 改程式前後，打包路由的測試全部通過，且回應內容一字不差。
  - spec「The packaging service answers the package routes」範例表的每一列都有測試，包括新寫明訊息的三列（400 的照片選擇格式錯誤、500 的 AI 任務資料格式錯誤、404 的打包任務不存在）。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。

  結果（2026-12-19，devcontainer）：
  - 測試先改：`tests/test_packager_service.py` 的打包情境改成經兩條路由，與 `tests/test_resource_routes.py` 完全重複的四組刪掉一份。程式還沒改時跑完整單元測試，767 個通過。
  - 範例表的每一列：Package route responses 的十列都在 `tests/test_resource_routes.py` 的 `PACKAGE_ROUTE_CASES`。其中 500「AI 任務資料格式錯誤，無法打包。」原本只在 `test_packager_service.py` 以內部請求驗證，這次補成路由的一列。
  - 程式再改：`routes/packages.py` 直接呼叫 `packager.service` 並在同一個模組轉成回應，刪除 `routes/package_responses.py`。
    - `tests/test_resource_routes.py` 原本 mock 內部 API 的兩個測試，改成 mock 打包規則，確認路由把 `job_id`、原樣的 `indices` 與 `context`，或 `package_id` 交給規則。
    - 「內部 API 回不能用的結果」那個測試已沒有對應的路徑，刪除。
    - 邊界測試的匯入鏈與匯入者清單拿掉 `routes.package_responses`。
  - 改程式後跑完整單元測試，766 個通過，回應內容的斷言都沒改；`ruff check` 與 `ruff format --check` 通過。
- [x] 1.3 [after: 1.2] 依設計「打包路由直接呼叫打包規則，打包服務忽略內部請求」與 spec「The packaging service serves only package routes and package workers」「Packaging service answers internal requests」（REMOVED）「The packaging service keeps collected log entries only for the current invocation」「Packaging service loads no extraction code」：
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

  結果（2026-12-19，devcontainer）：
  - 入口的第四個分支改成印 `event_ignored`（`reason` 是 `unsupported_event`）後回傳 `None`。
  - 刪除 `packager/api.py`、`PackagerOperation`、`PackagerErrorCode`；刪除前確認只剩 `packager/api.py` 使用這兩個型別。
  - 測試對應：
    - spec 範例表 ignored events 的四列在 `tests/test_packager_service.py` 的 `UnsupportedEventsTest`。
    - earlier invocations 的三列在 `tests/test_invocation_log_scope.py` 的 `PackagingServiceLogScopeTest`。
    - 打包服務的路由允許清單縮成 `routes` 與 `routes.packages`。
  - 搜尋 `request_package"`、`get_package"`、`packager.api`、`package_responses`、`PackagerOperation`、`PackagerErrorCode`，`src` 已沒有；`tests` 只剩幾種：
    - 被忽略的事件（spec 範例表與補充案例）。
    - 「HTTP 事件帶 `op` 欄位仍走路由」的測試事件。
    - mock 的目標 `packager.service.request_package`。
    - 邊界測試合成的匯入範例。
  - 另外修正兩處描述舊行為的註解：
    - `packager/service.py` 的「打包入口回 unavailable」改成「`routes.packages` 回 503」。
    - `router.is_http_api_event` 的說明改成「打包服務忽略其他事件」。
  - `tests/test_workers.py` 有一個早就存在的情境標註，指向已不存在的情境標題，改成指向 `Run the extraction worker for either kind of worker event / worker events`。
  - 完整單元測試 765 個通過，`ruff check` 與 `ruff format --check` 通過。
- [x] 1.4 [after: 1.3] 依設計「回應模組併回路由模組，未知路由改用 router 的同一個函式」與 spec「The job service loads only job code」：
  - **合併**：`routes.job_responses.job_status_response` 併入 `routes.jobs`，刪除 `routes/job_responses.py`；改寫提到它的註解（`job_service_app.py`、`routes/jobs.py` 的檔頭）。
  - **註解**（#81 第 6 條）：`job_service_app.py` 的模組說明、`routes/jobs.py` 的模組說明（`POST /api/photos` 那一項）與 `jobs/__init__.py` 的模組說明，不再寫「照片函式把收到的事件原樣轉來」，改成 API Gateway 直接送來（平台 1.3.1 起）。`job_service_app.py` 說明派送擷取 worker 的句子（非同步呼叫照片函式）照舊。
  - **測試**：改用 `routes.jobs` 的匯入；`tests/test_architecture_boundaries.py` 的任務服務匯入鏈只允許 `routes` 與 `routes.jobs`。
  - **`routes/jobs.py` 匯入 `jobs.service` 的邊界**（依設計同一個決策的「`routes/jobs.py` 匯入 `jobs.service` 的邊界」）：
    - 邊界測試的禁止清單拿掉 `jobs.service`，改成看守 `routes/jobs.py` 從 `jobs.service` 只用 `get`。
    - 狀態查詢的例外改從 `jobs.errors` 匯入。
    - 以合成的原始碼確認新規則擋得下 `create_submission`，也不會誤判只用 `get` 的寫法。

  驗證：
  - 暫時在 `routes/jobs.py` 加一行 `import routes.packages`，確認邊界測試失敗（確認後移除），失敗的測試名稱與訊息記在本任務下方。
  - 在 `apps/backend/src/job_service_app.py`、`apps/backend/src/routes/jobs.py`、`apps/backend/src/jobs/__init__.py` 搜尋「轉送」「轉來」「轉到」，沒有描述照片函式轉送提交的句子。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。

  結果（2026-12-19，devcontainer）：
  - 暫時在 `routes/jobs.py` 加 `import routes.packages`：`test_job_service_entry_loads_only_job_code` 失敗，訊息是「從 job_service_app 出發的匯入鏈不能包含 extraction、packager 或 playwright」，違規位置是 `job_service_app → routes.jobs → routes.packages → packager`。移除後通過。
  - 另外暫時讓 `routes/jobs.py` 呼叫 `job_service.create_submission`：新的 `test_job_routes_use_only_get_from_the_job_service` 失敗，訊息是「routes/jobs.py 從 jobs.service 只能用 get」，列出 `用到 jobs.service.create_submission` 的行號。移除後通過。
  - 合併與清理：
    - `routes/job_responses.py` 的回應組裝併入 `routes/jobs.py`（`_job_status_response`），內容只改了名稱與例外的匯入來源（改從 `jobs.errors`，與 `jobs.service` 用的是同一批類別），然後刪除該檔。
    - `src` 與 `tests` 已沒有 `job_responses`。
    - 三個檔案搜尋「轉送」「轉來」「轉到」都沒有結果。
  - 完整單元測試 770 個通過（新增 5 個邊界測試），`ruff check` 與 `ruff format --check` 通過。
- [x] 1.5 [after: 1.4] 依設計「照片函式只把 worker 事件交給 workers.dispatch，其他事件一律忽略」與 spec「The photo function runs only the extraction worker」「The photo function forwards regular job submissions to the job service」（REMOVED）「The photo function keeps collected log entries only for the current invocation」「API routes reject malformed request bodies」「The What's New endpoint is retired」「Debug output does not record request contents」「Extraction worker publishes the job result」：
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

  結果（2026-12-19，devcontainer）：
  - 改程式前（先只加新測試）：
    - `tests/test_photo_function_entry.py` 有 10 個子測試失敗，都停在「回傳值應為 `None`」（`test_ignore_events_that_are_not_worker_events` 與開著 `DEBUG_MODE` 的 `test_print_the_ignored_line_whatever_the_debug_mode_is` 各五列）：
      - `POST /api/photos` 被轉送給任務服務並建立任務，回 202。
      - `OPTIONS` 回 204 的 CORS preflight。
      - 字串事件、`requestContext` 是字串、空物件都回 404「未知的路徑: 」。
    - 驗證原本預期字串事件會拋錯；1.1 已讓 `extract_route_info` 不拋錯，所以實際是回 404，不是拋例外。
    - 新的 `test_photo_entry_loads_no_route_response_storage_job_rule_or_packaging_code` 失敗，違規是 `app → response_builder`、`app → router`、`app → routes.photos`。
    - worker 事件照常執行的兩個測試，改前就通過，留作回歸保護。
  - 改程式後新測試全部通過。暫時在 `app.py` 加 `import storage`，有兩個測試失敗，移除後通過：
    - `test_only_repositories_import_storage`：「只有 jobs/repository.py 與 packager/repository.py 可以匯入 storage」。
    - `test_photo_entry_loads_no_route_response_storage_job_rule_or_packaging_code`：違規是 `app → storage`。
  - 搜尋結果：`src` 搜尋 `PACKAGER_FUNCTION_NAME`、`find_handler`、`routes.photos`、`routes/photos.py` 沒有結果；`flow_wiring.stand_in_for_job_service_http_events` 已沒有使用者，連同定義刪除。
  - 測試接線的調整：
    - `Backend.request` 預設改送任務服務入口（與 API Gateway 現在的接法相同），另有 `entry` 參數，測照片函式忽略事件時指定 `Entry.PHOTO`；所以擷取 worker 的既有測試只改了 docstring 的「經照片函式轉送」字樣，邏輯沒改也通過。
    - `run_dispatched_workers` 與 `photo_function_calls` 只認 `EXTRACTION_FUNCTION_NAME`。
    - `INVOKED_FUNCTION_ARN` 只剩照片函式 Lambda context 的 `invoked_function_arn` 與比對兩支函式 ARN 不同的斷言，沒有測試再以它派送照片函式。
  - 被刪的 `tests/test_photo_submission_forward.py` 有兩個測試，驗證主 spec `photo-jobs` 仍有效的情境。這兩個測試搬到新檔 `tests/test_photo_job_routes.py`，改成直接送給任務服務入口：
    - 「Follow both kinds of jobs through the same routes」。
    - 「Refuse a body that selects an operation」。
  - 完整單元測試 756 個通過，`ruff check` 與 `ruff format --check` 通過。
- [x] 1.6 [after: 1.5] 依設計「模板收回照片函式的權限、S3 設定與匯出」與 spec「Environments are defined by shared templates」「Python self-invocation accepts qualified function ARNs」「Packaging service owns package storage access」「Service routes in the API template have handlers in the service route tables」「Test extraction infrastructure can be provisioned independently」：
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

  結果（2026-12-19，devcontainer）：
  - 暫時在 `PythonPolicy` 加回 `S3BucketObjectCheck`（`s3:ListBucket`，資源是儲存桶），`infra/contract/shared` 有 5 個測試失敗：
    - `TestPhotoResourcesProductionPolicies`：「正式照片函式政策：statement "S3BucketObjectCheck" 多出動作 s3:ListBucket：照片函式不讀寫任何 S3 物件，政策不能有任何 S3 動作或萬用動作」，另報資源不在允許的範圍內。
    - `TestPhotoResourcesTestEnvironmentPolicies`：同樣兩則，前綴是「測試照片函式政策」。
    - `TestPhotoFunctionRoleAllowsOnlyJobServiceInvoke`：兩個 stack 的政策與角色各自報「多出動作 s3:ListBucket」。
    - `TestPackagerRoleS3Access`：「正式的照片函式角色 不應該有任何 S3 動作」，實際有 `map[bucket:[s3:ListBucket]]`；測試環境同樣。
    - `TestPhotoResourcesBucketNameComesFromImport`：匯入儲存桶名稱的次數不符。
  - 移除後，`gofmt -l` 沒有輸出，`go vet ./...` 沒有問題，`go test -race -count=1 ./...` 六個套件都通過。
  - `cfn-lint infra/photo-resources.yaml` 沒有錯誤（cfn-lint 1.61.0）。
  - 完整單元測試 756 個通過。
  - 模板改動前後：
    - `PythonPolicy` 原本有 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`、`LambdaJobServiceInvoke` 五個 statement，改後只剩 `LambdaJobServiceInvoke`，它的 Action 與 Resource 都沒變。
    - `PythonFunction` 的環境變數剩下 `DEBUG_MODE`（只有正式環境有）與 `JOB_SERVICE_FUNCTION_NAME`。
    - 刪除輸出 `PythonFunctionArn` 與匯出 `<環境>-PythonFunctionArn`。
  - 照片函式入口的匯入鏈（`app`、`blog_url`、`data_models`、`extraction.*`、`helper`、`jobs.client`、`jobs.errors`、`workers`）不讀被刪的環境變數，也不碰 `storage`。
  - `JobServiceFunctionArn` 的說明照實寫成「給同一環境的 API Gateway stack 與 AI 解析器 stack 匯入」（`infra/ai-parser.yaml` 也匯入它），design 已同步。
  - `apps/backend/tests/flow_wiring.py` 的 `S3_BUCKET_NAME` 保留：同一個行程裡的任務服務與打包服務入口仍經 `storage.s3` 讀它。
- [x] 1.7 [after: 1.6] 依設計「版號、回復與文件」：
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

  結果（2026-12-19）：
  - 版號：`uv version --bump patch --no-sync` 把 3.0.1 改成 3.0.2（`pyproject.toml` 與 `uv.lock` 各一行）。devcontainer 內 `uv sync --locked` 通過，`test_build_config_versions.py` 的 21 個測試通過。
  - 搜尋結果（五份文件，依序是 `apps/backend/CLAUDE.md`、`apps/backend/README.md`、`docs/README_zh-TW.md`、`docs/README_en-US.md`、`infra/README.md`）：
    - `目前正式是`：0、0、0、0、0。
    - `backend-v3.0.1`：1、1、1、1、2，都寫成「合併當時正式是 `backend-v3.0.1`」，描述 05 的合併前提。
    - `Service Unavailable`：
      - 前四份各 1 處：2026-12-16 對三條資源路由的實測紀錄。
      - `infra/README.md` 有 3 處：打包服務並行名額的同一項實測，以及「API Gateway 改接任務服務的部署」內的完整說明。
    - `routes.photos`：都是 0。
    - `find_handler`：CLAUDE.md 3 處、`infra/README.md` 1 處，都是「已在 3.0.2 刪除」。
    - `packager.api`：CLAUDE.md 2 處，都是「後端 3.0.2 前」的歷史說明。
    - `PythonFunctionArn`：只出現在 05 的改接、06 刪除輸出、回復下限與三步順序、匯出表的移除說明，以及路由比對測試把它當成不認得的匯出。
  - 主對話審閱時另外修正兩件事：
    - 合併前確認匯入方的做法：`naver-readonly` 沒有 `cloudformation:ListImports` 權限（實測回 `AccessDenied`）。文件與 2.2 改成兩種做法：測試環境以 `naver-test-deployer` 執行 `list-imports`；正式環境以 `naver-readonly` 讀每個 stack 已部署的模板，確認沒有 `Fn::ImportValue` 匯入 `PythonFunctionArn`。design 同步。
    - 正式變更清單的預覽：比照先前幾次的正式預覽，`PythonImageUri` 換成演練時建置的映像。預期清單多了 `PackagerFunction` 與 `JobServiceFunction` 的映像（Modify），2.2 與 design 同步。
  - `test_resource_routes.py` 的打包結果照實寫成十種（`PACKAGE_ROUTE_CASES` 有十列）。
  - 五份文件的 `\ud` 跳脫數與改前相同（3、3、3、3、0）。
  - `spectra analyze` 只有 3 個原本就有的建議，`spectra validate` 通過。

## 2. 演練與上線

- [x] 2.1 [after: 1.7] 在測試環境演練，做法見設計「演練與上線」。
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
  - 測試環境的變更清單只有 `PythonPolicy`（Modify）與 `PythonFunction`（Modify）兩項，沒有 `Replacement: True`；執行後 `test-photo-resources` 的輸出與 `list-exports` 都沒有 `PythonFunctionArn`（變更集只列資源，不列輸出）。
  - 兩種任務都 `completed`、打包完成。
  - 直接呼叫的四個事件都回 `null`，各留一行 `event_ignored`，沒有錯誤。
  - 照片函式日誌群組沒有 `AccessDenied` 與錯誤。
  - 任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。

  **演練紀錄（2026-12-19 UTC，分支 commit `1d6589b`）**：

  - **前提**：
    - `test-api-gateway` 已是平台 1.3.1（Deploy Test run 50351609228）。
    - `naver-readonly` 沒有 `cloudformation:ListImports` 權限（實測回 `AccessDenied`），改以 `naver-test-deployer` 執行 `list-imports --export-name test-PythonFunctionArn`，回「Export 'test-PythonFunctionArn' is not imported by any stack.」。
    - 另以 `naver-readonly` 對帳戶內每個 stack 執行 `get-template` 搜尋 `PythonFunctionArn`：只出現在兩個 api-gateway 模板開頭的註解（「不再匯入」）與兩個 photo-resources 自己的輸出，沒有任何 `Fn::ImportValue`。
  - **部署**：
    - Deploy Test run 50453358957 部署分支（建置與部署兩個 job 都成功，06:22–06:24；模板取自 `main`），結束後執行 `gh workflow disable deploy-test.yml`（狀態 `disabled_manually`）。
    - 以 `naver-test-deployer` 建立 `test-photo-resources` 的變更集，參數只有 `infra/params/test-photo-resources.json` 加上 `PythonImageUri` 沿用現值（`UsePreviousValue`）。變更清單剛好兩項：`PythonFunction` Modify（`Environment`、`Description`，`RequiresRecreation: Never`）；`PythonPolicy` Modify（`PolicyDocument`，`RequiresRecreation: Never`）。沒有 `Replacement: True`，沒有其他資源。輸出的移除不列在變更清單裡，以執行後的輸出與匯出確認（見下一點）。
    - 06:25:18 執行，06:25:54 `UPDATE_COMPLETE`（`PythonPolicy` 06:25:22–06:25:41，`PythonFunction` 06:25:44–06:25:51）。
    - 執行後：stack 輸出只剩 `PackagerFunctionArn`、`JobServiceFunctionArn`；`test-` 開頭的匯出剩 `test-GoFunctionArn`、`test-JobServiceFunctionArn`、`test-PackagerFunctionArn`、`test-PhotoBucketName`，`test-PythonFunctionArn` 已不存在。照片函式的環境變數只剩 `JOB_SERVICE_FUNCTION_NAME`（測試環境沒有 `DEBUG_MODE`），描述是 `Dedicated test Python extraction worker.`；角色的受管政策 `test-photo-resources-python-photo-policy` 只有一個 statement（`LambdaJobServiceInvoke`，`lambda:InvokeFunction`，資源是 `…:function:test-photo-resources-python-jobs` 與加上 `:*` 的 ARN），另一個是寫自己日誌的基本執行政策，沒有內嵌政策。
  - **Web 操作**（Claude in Chrome，本機 `http://localhost:4173/app` 指向測試 API；`/api/packages` 的回應在頁面內把下載網址換成 `#zip-ready`，ZIP 只在頁面內讀取，下載資料夾沒有新增 ZIP；GIF 依任務省略）：
    1. 一般任務 `afef10b4`（任務服務冷啟動），網址 `https://m.blog.naver.com/edament/224238392216`：約 8 秒後 `completed`、23 張。全部下載：打包完成，ZIP 23 個檔案、82,847,249 bytes（和 04、05 相同）。之後以同一個任務再送一次 `POST /api/packages`，命中快取回 200（490 ms），`file_count` 23、`file_size` 82,847,249，下載回來的 ZIP 同樣 23 個檔案。
    2. AI 任務 `37f07d54`，網址 `https://m.blog.naver.com/danharutravel/224192039897`：`POST /api/photos/agent` 202，1,135 ms；202 之後約 7.2 s `completed`、8 張（輪詢 2 次，96–115 ms）。全部下載：`POST /api/packages` 202，555 ms，約 3.5 s 後完成（輪詢 1 次，97 ms），ZIP 8 個檔案、2,920,114 bytes（和 04、05 相同）。
    3. 不存在的文章 `1a8a4c86`（一般任務，熱），網址 `https://blog.naver.com/edament/999999999999`：`POST /api/photos` 202，368 ms（05 是 350 ms）；約 9.6 s `completed`、34 張（Naver 對不存在的文章編號顯示部落格的其他文章，和 02 到 05 的演練相同，既有行為）。
    4. Web 的 console 沒有錯誤或例外。
  - **直接呼叫**（`naver-test-deployer`，`aws lambda invoke --log-type Tail`）：

    | 事件 | 函式 | 回傳 | 日誌 | Duration |
    | --- | --- | --- | --- | --- |
    | API Gateway 形狀的 `POST /api/photos`（帶 `Idempotency-Key`、`x-forwarded-for` `203.0.113.7`、`requestContext.accountId` `123456789012` 與帶標記的網址） | 照片函式 | `null`，沒有 `FunctionError` | 剛好一行 `{"event": "event_ignored", "reason": "not_a_worker_event"}` | 1.49 ms |
    | 字串 `"requestContext http"` | 照片函式 | `null` | 同上一行 | 2.62 ms |
    | `{"requestContext": "http"}` | 照片函式 | `null` | 同上一行 | 1.07 ms |
    | `{"op": "get_package", "package_id": "p1"}` | 打包服務 | `null` | 剛好一行 `{"event": "event_ignored", "reason": "unsupported_event"}` | 2.56 ms |

    四次呼叫都沒有讀寫 S3、沒有呼叫其他函式（任務服務與打包服務的日誌群組在同一時間沒有對應的紀錄），也沒有建立任務（第一個事件的標記網址沒有進入任何日誌群組）。
  - **照片函式**（`/aws/lambda/test-photo-resources-python-photo-parser`，06:25:54 之後，以 `filter-log-events` 讀全部紀錄）：5 次呼叫，2 次是擷取 worker、3 次是上面的直接呼叫，沒有任何 HTTP 請求送到它。`AccessDenied`、`ERROR`、`Traceback`、`Task timed out`、`submission_forward` 都是 0。`job_service_call` 全部成功：`claim` ok 361 ms／146 ms、`complete` queued 105 ms／78 ms、`save_extraction_log` ok 192 ms／235 ms。和 05 演練並列：

    | 項目 | 05（平台 1.3.1 演練，後端 3.0.1 映像） | 06（後端 3.0.2 映像） |
    | --- | --- | --- |
    | 23 張的 worker（冷啟動） | Init Duration 2,839.66 ms、Duration 8,188.37 ms、Max Memory Used 678 MB | Init Duration 2,103.66 ms、Duration 8,348.12 ms、Max Memory Used 641 MB |
    | 34 張的 worker（熱） | Duration 5,200.11 ms、688 MB | Duration 6,480.57 ms、693 MB |
    | 直接呼叫的忽略事件 | 沒有這一項 | 1.07–2.62 ms、693 MB（同一個執行環境） |

    Init Duration 少了約 736 ms，方向符合「匯入的模組變少」的推論，但各只有一次冷啟動的樣本，不能當成結論；擷取的 Duration 主要取決於 Naver 與瀏覽器，兩次的差異不屬於這次的變更。
  - **任務服務**（`/aws/lambda/test-photo-resources-python-jobs`）：REPORT 26 行。冷啟動處理第一筆 `POST /api/photos`：Init Duration 3,495.15 ms、Duration 303.99 ms，合計約 3.8 s，低於 02 設計的 5 s 門檻；另一個執行環境冷啟動一次（Init 543.46 ms）；其他熱呼叫 24.74–245.73 ms；Max Memory Used 81–85 MB。`job_result_ignored`、`job_result_failed`、`dispatch_failure`、`submit_rejected`、`http_route_unknown`、`ERROR` 都是 0。
  - **打包服務**（`/aws/lambda/test-photo-resources-python-packager`）：Init Duration 1,007.67 ms（`POST /api/packages`，Duration 465.90 ms）、610.47 ms（輪詢落到新的執行環境）；23 張打包的 worker Duration 6,412.51 ms、356 MB；`get_packageable` ok 5 次（81–191 ms）。`image_host_blocked`、`package_log_not_saved` 與錯誤都是 0；另有直接呼叫的那一行 `event_ignored`。
  - **Go**（`/aws/lambda/test-ai-parser-go-photo-parser`）：提交 Init 377.19 ms、Duration 353.08 ms、39 MB；worker Duration 3,228.65 ms、40 MB。`job_service_call`：`create` 182 ms、`confirm_dispatch` 125 ms、`claim` 107 ms 都是 ok，`complete` queued 56 ms；`model_call` 成功一次，`job_summary` 是 `completed`、8 張。沒有 ERROR、panic、Task timed out、AccessDenied。
  - **Deploy Test**：維持停用，合併後在 2.3 恢復並部署 `main`。

  驗證結果：變更清單只有 `PythonPolicy`（Modify）與 `PythonFunction`（Modify），輸出 `PythonFunctionArn` 與匯出 `test-PythonFunctionArn` 已移除，沒有 `Replacement: True`；一般任務與 AI 任務都 `completed`、打包完成；直接呼叫的四個事件都回 `null`，各留一行 `event_ignored`，沒有錯誤；照片函式日誌群組沒有 `AccessDenied` 與錯誤；任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。全部通過。
- [x] 2.2 [after: 2.1] 依設計「演練與上線」的合併前確認，在 PR 合併前完成兩項確認，結果寫在本任務下方，帳號 ID 遮蔽。
  - **05 已上線**：
    - 確認 `prod-PythonFunctionArn` 沒有匯入方：`naver-readonly` 沒有 `cloudformation:ListImports` 權限（2026-12-19 實測回 `AccessDenied`），改以 `naver-readonly` 讀帳戶內每個 stack 目前部署的模板，搜尋 `PythonFunctionArn`，只能出現在註解與 photo-resources 自己的輸出，不能出現在 `Fn::ImportValue`（做法見 `infra/README.md` 的「刪除照片函式轉送與路由、收回權限的部署」）。
    - 以 `gh` 確認 `platform-v1.3.1` 的 tag（05 封存時已確認指向 `7c29274`）與它的 Platform CD run 50351622673 成功（第 2 次執行）。
  - **預覽變更清單**：比照 `infra/README.md` 的發版檢查清單，預覽 `prod-photo-resources` 的變更清單；`PythonImageUri` 換成演練時 Deploy Test 建置的映像位址（帶 digest，只建立變更集、不執行），才看得到三支函式的映像變更，做法同先前幾次的正式預覽。

  驗證：
  - 兩項確認都成立。
  - 變更清單只有 `PythonPolicy`（Modify）、`PythonFunction`（Modify，映像與環境變數）、`PackagerFunction` 與 `JobServiceFunction`（Modify，映像），沒有 `Replacement: True`（變更集只列資源，輸出的移除在 2.3 部署後確認）。

  **確認紀錄（2026-12-19 UTC）**：

  - **`prod-PythonFunctionArn` 沒有匯入方**（06:31，`naver-readonly`）：對帳戶內 12 個 stack（狀態為 `CREATE_COMPLETE`、`UPDATE_COMPLETE`、`UPDATE_ROLLBACK_COMPLETE`、`IMPORT_COMPLETE`）讀目前部署的模板並搜尋 `PythonFunctionArn`：
    - `prod-api-gateway` 與 `test-api-gateway` 各一處，都在第 16 行的註解（平台 1.3.1 寫的「不再匯入」）。
    - `prod-photo-resources` 兩處，是它自己的輸出 `PythonFunctionArn` 與匯出名稱。
    - `test-photo-resources` 已沒有（2.1 已套用分支的模板）。
    - 其他 8 個 stack 都沒有，沒有任何 `Fn::ImportValue` 匯入它。
    - PR #184 的 LKAIKit 審查指出狀態篩選會漏掉回滾失敗、更新中這類 stack，文件的指令改成列出所有沒有刪除的 stack。依新指令重跑（06:45）：一樣是 12 個 stack（11 個 `UPDATE_COMPLETE`、1 個 `CREATE_COMPLETE`，沒有其他狀態），結果相同。
  - **平台 1.3.1 已上線**：`platform-v1.3.1` 的 tag 指向 `7c29274`；Platform CD run 50351622673 的結論是 `success`（第 2 次執行，head `7c29274`）。
  - **正式變更清單的預覽**（06:33，暫時啟用 `naver-prod-deployer`）：
    - 以分支上的 `infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json` 執行 `aws cloudformation deploy --no-execute-changeset`。`PythonImageUri` 換成 2.1 由 Deploy Test 建置的映像（`test-python-photo-parser@sha256:a7ae6907…`，帶 digest；正式現值是 `naver-blog-image-downloader-lambda@sha256:9e9573ba…`）。
    - 第一次執行在 `CreateChangeSet` 得到 `AccessDenied`（「Cross-account pass role is not allowed.」），沒有建立變更集。原因是腳本讀帳號 ID 時，剛啟用的金鑰還沒有完全生效，帳號 ID 是空字串，組出的執行角色 ARN 少了帳號。腳本改成重試到讀出 12 位數的帳號 ID 後，第二次成功。
    - 變更清單剛好 4 項，都是 Modify、`Replacement: False`、`RequiresRecreation: Never`：
      - `PythonPolicy`（`PolicyDocument`）：statement 從 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`、`LambdaJobServiceInvoke` 五個，變成只剩 `LambdaJobServiceInvoke`（`lambda:InvokeFunction`，資源是 `…:function:prod-photo-resources-python-jobs` 與加上 `:*` 的 ARN，和前一版相同）。
      - `PythonFunction`（`Code` 與 `Environment`）：環境變數移除 `PACKAGER_FUNCTION_NAME` 與 `S3_BUCKET_NAME`，沒有新增、沒有改值；描述不變。
      - `PackagerFunction`、`JobServiceFunction`：只有 `Code`（映像）。
    - 輸出的移除不列在變更清單裡；模板已沒有 `PythonFunctionArn` 輸出（1.6 的合約測試 `TestPhotoResourcesExports` 看守），2.1 在測試環境執行後已確認輸出與匯出都消失。
    - 之後：刪除變更集（剩 0 個），stack 仍是 `UPDATE_COMPLETE`（最後更新 2026-12-18T15:43:05Z，沒有被改動），正式輸出仍是三個（`PackagerFunctionArn`、`PythonFunctionArn`、`JobServiceFunctionArn`）。
    - 金鑰在腳本結束時停用（兩次執行都是），`list-access-keys` 是 `Inactive`，`aws sts get-caller-identity --profile naver-prod-deployer` 回 `InvalidClientTokenId`。

  驗證結果：兩項確認都成立；變更清單只有 `PythonPolicy`（Modify）、`PythonFunction`（Modify，映像與環境變數）、`PackagerFunction` 與 `JobServiceFunction`（Modify，映像），沒有 `Replacement: True`。通過。
- [x] 2.3 [after: 2.2] 開 PR（本文寫 `Closes #116` 與 `Refs #69`），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：確認 Backend CD 建立 `backend-v3.0.2` 並部署成功。
  - **正式確認**：做法見設計「演練與上線」的上線後確認，正式送一篇一般任務與一篇 AI 任務，各打包一次。

  驗證：
  - 兩種任務都完成、打包完成。
  - 照片函式日誌群組沒有 `AccessDenied`、`event_ignored` 與錯誤。
  - 任務服務沒有錯誤，兩個 Logs Insights 查詢都是 0 筆。
  - 三支函式的 `Errors`、`Throttles` 與任務服務的 `AsyncEventsDropped` 沒有異常。
  - `prod-photo-resources` 的輸出與 `list-exports` 都沒有 `PythonFunctionArn`（以 `naver-readonly` 確認）。

  **上線紀錄（2026-12-19 UTC）**：

  - **PR 與審查**：PR #184（`Closes #116`、`Refs #69`）。`/code-review high` 沒有重要問題。LKAIKit 審查三輪，處理方式如下：
    - 第一輪是 🟢，其中屬於文件寫錯事實或可能誤導的項目已在 `b7d138d` 修正：正式環境匯入方檢查改成列出所有沒有刪除的 stack、補上 2.5.0 到 3.0.1 映像的相容性依據、proposal 的 Impact 補上六個檔案、spec 拿掉過時的「later」。
    - 第二輪有一個 🟡：變更清單的預期把「輸出 `PythonFunctionArn` 被移除」列成一項，但變更集不列輸出。已在 `3adc822` 修正。
    - 第三輪是 🟢。其餘可選優化記到 #81。
    - CI 全部通過。06:45:03 以 squash 合併成 `27f7e0d`，#116 由 PR 關閉。
  - **部署**：Backend CD run 50456130818 成功（Build image、Deploy to production、Release 三個 job 都是 `success`），`backend-v3.0.2` 的 tag 指向 `27f7e0d`，Release 在 06:53:07 發布。
    - `prod-photo-resources` 在 06:49:39 開始更新，06:51:23 `UPDATE_COMPLETE`。事件順序：`PythonPolicy` → `JobServiceFunction` → `PythonFunction` 與 `PackagerFunction`，只有 `UPDATE_IN_PROGRESS`／`UPDATE_COMPLETE`，沒有取代。
    - 更新之後：
      - 輸出只剩 `PackagerFunctionArn`、`JobServiceFunctionArn`。
      - `prod-` 匯出剩 `GoFunctionArn`、`JobServiceFunctionArn`、`PackagerFunctionArn`、`PhotoBucketName`，`prod-PythonFunctionArn` 已消失。
      - 照片函式的環境變數只有 `DEBUG_MODE` 與 `JOB_SERVICE_FUNCTION_NAME`。
      - 照片函式的角色只附加基本執行政策與受管政策 `PythonPolicy`（版本 v20），沒有內嵌政策。`PythonPolicy` 只剩一個 statement：`LambdaJobServiceInvoke`（`lambda:InvokeFunction`，資源是 `…:function:prod-photo-resources-python-jobs` 與加上 `:*` 的 ARN）。
  - **測試環境**：06:50 以 `gh workflow enable deploy-test.yml` 恢復 Deploy Test，以 Deploy Test run 50456190157 部署 `main`（成功）。`test-photo-resources` 在 06:51:05 `UPDATE_COMPLETE`，`PythonImageUri` 是 `main` 建置的映像（`test-python-photo-parser@sha256:37172f71…`）。
  - **正式確認**（Claude in Chrome，正式 Web 1.9.0 以上的 `/app`；06:54 開始）：
    - **一般任務**（`edament/224238392216`）：
      - `job_id` `8c5fa706…`，`completed`，23 張照片。
      - `POST /api/photos` 3,835 ms：部署後第一次呼叫任務服務，任務服務冷啟動 Init 2,938.64 ms。
    - **一般任務的打包**：
      - 按「下載全部」時，Web 會以 `window.location.href` 下載，ZIP 會存到使用者的電腦，所以不按這個鈕，改在頁面內用同一組 API 打包。
      - `POST /api/packages` 建立打包 `b72449fe…`，打包文件建立於 06:55:17，06:55:23 `completed`（約 6 秒）。
      - 頁面內讀 ZIP 被正式儲存桶的 CORS 擋下（`Failed to fetch`），所以改以 `naver-readonly` 讀 S3：`images.zip` 是 82,847,249 位元組，和 2.1 演練的 ZIP 相同。
      - 同一組請求再送一次是快取命中：200，422 ms，`file_count` 23，`file_size` 82,847,249。
    - **AI 任務**（`danharutravel/224192039897`）：
      - `job_id` `71f47415…`，`completed`，8 張照片；`POST /api/photos/agent` 904 ms。
    - **AI 任務的打包**：
      - `POST /api/packages` 202（507 ms），輪詢 1 次後 `completed`（約 1.6 秒）。
      - `file_count` 8，`file_size` 2,920,114，和 2.1 演練相同。
    - 瀏覽器主控台沒有錯誤；只有主控台監聽開始之後的紀錄看得到。
  - **日誌**（`naver-readonly`，06:51:23 起到 06:57，`filter-log-events` 讀全部紀錄）：
    - **照片函式**（`/aws/lambda/naver-blog-image-downloader`）：
      - 91 行，1 次呼叫，就是一般任務的擷取 worker：冷啟動 Init 1,600.50 ms、Duration 10,177.36 ms、Max Memory Used 682 MB。
      - `job_service_call`：`claim` `ok` 361 ms、`complete` `queued` 99 ms、`save_extraction_log` `ok` 122 ms。
      - 以下都是 0：`AccessDenied`、`event_ignored`、`[ERROR]`、Traceback、`Task timed out`、`submission_forward`、`worker_event_ignored`。
    - **任務服務**（`/aws/lambda/prod-photo-resources-python-jobs`）：
      - 63 行，19 次呼叫，冷啟動 1 次（Init 2,938.64 ms），最長 Duration 303.44 ms。
      - 以下都是 0：錯誤、`AccessDenied`、`job_result_ignored`、`job_result_failed`、`dispatch_failure`、`submit_rejected`、`http_route_unknown`。
      - Logs Insights 依 `infra/README.md`「合併後的確認」第 3 點查詢，三個查詢都是 0 筆：
        1. `job_result_ignored`，條件是 `op = "complete"`，而且 `reason` 是 `expired`，或 `not_processing` 且 `status = "failed"`。
        2. `op = "complete"` 的 `job_result_failed`。
        3. 兩種事件合計。
      - 第一次查詢掃描的紀錄數是 0，所以把範圍往前多算 60 秒，先以 `stats count()` 確認 Insights 看得到 63 筆，再重跑三個查詢。
    - **打包服務**（`/aws/lambda/prod-photo-resources-python-packager`）：
      - 45 行，11 次呼叫，冷啟動 2 次（Init 1,644.50 ms 與 670.88 ms）。
      - `get_packageable` 5 次都是 `ok`（75 到 192 ms）。
      - 錯誤、`AccessDenied`、`event_ignored`、`http_route_unknown` 都是 0。
    - **Go**（`/aws/lambda/prod-ai-parser-go-photo-parser`）：
      - 12 行，2 次呼叫。
      - `job_service_call`：`create` 174 ms、`confirm_dispatch` 108 ms、`claim` 122 ms，都是 `ok`；`complete` 是 `queued`，64 ms。
      - `model_call` 是 `success`，`job_summary` 8 張照片。
      - 錯誤與 `AccessDenied` 都是 0。
      - 第一次查詢用錯了日誌群組名稱（`/aws/lambda/prod-ai-parser`）而被拒絕，改用 stack 資源列出的名稱。
  - **指標**（06:50 起，`AWS/Lambda`）：
    - 照片函式：Invocations 1、Errors 0、Throttles 0。
    - 任務服務：Invocations 19、Errors 0、Throttles 0、`AsyncEventsDropped` 0。
    - 打包服務：Invocations 11、Errors 0、Throttles 0。
  - **匯出**：見上面「部署」，`prod-photo-resources` 的輸出與 `list-exports` 都沒有 `PythonFunctionArn`。

  驗證結果：兩種任務都完成、打包完成；照片函式日誌群組沒有 `AccessDenied`、`event_ignored` 與錯誤；任務服務沒有錯誤，Logs Insights 查詢都是 0 筆；三支函式的 `Errors`、`Throttles` 與任務服務的 `AsyncEventsDropped` 都是 0；正式的 `PythonFunctionArn` 輸出與匯出都已消失。通過。

## 3. 進度記錄

- [x] 3.1 [after: 2.3] 依設計「記錄 get 操作的呼叫者」「開 issue 移除過渡用的舊任務分支」與 roadmap 進度記在 issue 樹的做法：
  - **`get` 的呼叫者**：在 `apps/backend/src`、`apps/backend-go`、`apps/web/src` 搜尋送出 `get` 操作的程式；沒有呼叫者時開新 issue「移除任務服務沒有呼叫者的 get 操作」，本文引用 #69 的交接與搜尋結果。
  - **過渡分支**：開新 issue「移除 03、04 之前任務的過渡分支」，本文列出設計中的兩段分支、刪除條件（04 在正式環境上線超過 1 天）、要一起改的共用範例，以及 Web 兩個檔案的過時註解（下一次 Web 發版時改）。
  - **#69**：留言寫出 06 已完成、`get` 的呼叫者與新 issue 編號；勾選本文的完成項目後關閉 #69。
  - **#75**：更新步驟表，C 標成完成。
  - **#116**：確認已由 PR 關閉。

  驗證：
  - #69 已關閉，留言與 #75 的步驟表都已更新。
  - `get` 沒有呼叫者時，新 issue 已建立。
  - 過渡分支的 issue 已建立，本文有刪除條件與 Web 的兩個檔案。

  **進度紀錄（2026-12-19 UTC）**：

  - **`get` 的呼叫者**：在 `apps/backend/src`、`apps/backend-go`、`apps/web/src` 搜尋，結果是沒有呼叫者，已開 #185「移除任務服務沒有呼叫者的 get 操作」，本文引用 #69 的交接與搜尋結果。
    - Python 只有 `jobs/api.py` 處理 `get`；客戶端 `jobs/client.py` 只送 `get_packageable`、`claim`、`complete`、`fail`、`save_extraction_log`。
    - Go 只用 `create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`complete`、`fail` 六個操作常數，沒有 `get` 的常數。
    - Web 只呼叫 HTTP 路由（`/api/photos`、`/api/photos/agent`、`/api/jobs/`、`/api/packages`、`/api/packages/`）。
  - **過渡分支**：已開 #186「移除 03、04 之前任務的過渡分支」。本文列出：
    - 兩段分支：`_stored_parser` 與 `claim_legacy_without_parser`；`regular_job_deadline` 的 `created_at` 退路與 `REGULAR_JOB_LIFETIME_SECONDS`。
    - Go 測試 `examplesNotSentByGoClient` 要一起拿掉的範例名稱。
    - 刪除條件：`jobs/` 底下已經沒有缺少 `parser` 欄位的任務文件（04 之前建立的舊任務都已被 S3 生命週期刪除），刪除前以 `naver-readonly` 讀 `jobs/*/*_results.json` 確認。
      - 依據：S3 以物件最後一次寫入的時間加 1 天、再往後取到下一個 UTC 午夜算到期，到期之後才非同步刪除。舊任務被擷取 worker 寫回結果或被狀態查詢收斂時，最後寫入時間也會更新，所以看「最後寫入時間早於某個時間點」不準，要直接看有沒有 `parser` 欄位。
      - 2026-12-19 07:08 UTC 的實際狀況（`naver-readonly`，唯讀）：`jobs/` 有 15 份任務文件，3 份沒有 `parser` 欄位，最後寫入都在 2026-12-17，已在 2026-12-19 00:00 UTC 到期，但還沒被刪除。
      - 06 封存前的 `/spectra-review`（審查 PR #184 的程式與文件）指出後更正：原本寫「04 在正式環境上線超過 1 天，最早在 2026-12-19 14:37 UTC 之後」，沒有算進取到午夜與非同步刪除；#186 本文同步更正。
    - Web 的過時註解：`apps/web/src/lib/api/photos.ts` 與 `apps/web/src/lib/api/client.ts`，下一次 Web 發版時改。
  - **#75**：步驟表 C 那一列改成「#69（2026-12-19 完成）」，補上 `backend-v3.0.2`，版號欄改成「Python patch（3.0.2，2026-12-19 完成）」。
  - **#116**：PR #184 在 06:45:03 合併時自動關閉（06:45:04）。
  - **#81**：留言列出 06 的範圍外項目（`infra/platform/api-gateway.yaml` 的檔頭註解、`apps/backend-go/infra_contract_test.go` 的「兩支 Python 函式」）與 PR #184 審查沒有修的可選優化，共 10 項（issuecomment-7862771500）。
  - **#69**：本文剩下的五個勾選項目都已逐一確認完成：
    - `get`：已開 #185。
    - 照片函式改成擷取 worker：06 完成。
    - 打包需求的改寫：04 封存時完成，PR #179。
    - `photo-jobs` spec：01 封存時新增，PR #173。
    - #67 的過渡結構：06 完成。

    #70 交接的相容規則也已寫在 `contracts/job/README.md`。第一次更新本文與留言被 Claude Code 的自動權限檢查擋下，擁有者允許後執行：
    - 本文五個項目勾選並附上完成的 PR。
    - 留言（issuecomment-7862800572）寫出 06 的結果、`get` 沒有呼叫者、#185 與 #186。
    - 以 `completed` 關閉 #69。
