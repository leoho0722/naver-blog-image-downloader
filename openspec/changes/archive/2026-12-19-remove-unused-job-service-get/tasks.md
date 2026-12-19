## 1. 測試先改成不依賴 get（移除之前，測試照樣全部通過）

- [x] 1.1 依設計「以 get 當範例的測試改用 get_packageable，驗證 get 規則的測試改走狀態查詢路由或刪除」，把「分辨內部請求與 HTTP 請求」的範例事件從 `get` 改成 `get_packageable`，行為與斷言不變：
  - `apps/backend/tests/test_resource_routes.py`：
    - `test_internal_request_still_goes_to_the_internal_api`：已完成的任務送 `{"op": "get_packageable", "job_id": JOB_ID}`，仍回 `{"ok": True, "job": job}`，沒有 `http_route_unknown`。
    - `test_http_event_with_internal_fields_is_not_an_internal_request`：事件另外帶的欄位改成 `{"op": "get_packageable", ...}`，仍回 404，沒有 S3 呼叫。
  - `apps/backend/tests/test_regular_job_submission.py`：`test_treat_an_http_event_with_internal_fields_as_a_submission` 事件另外帶的 `op` 改成 `get_packageable`，仍回 202。
  - `apps/backend/tests/test_http_helpers.py`：內部請求的範例改成 `{"op": "get_packageable", "job_id": "j1"}`，`is_http_api_event` 仍回 `False`。
  - `apps/backend/src/router.py`：`is_http_api_event` docstring 裡內部請求的範例改成 `{"op": "get_packageable", ...}`。只改註解，不改行為。
  - 每個改動的測試同步更新 docstring 裡的範例。

  驗證：在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest tests.test_resource_routes tests.test_regular_job_submission tests.test_http_helpers`，全部通過；agent 審閱改動，確認只換了事件，斷言沒有變。

- [x] 1.2 依設計「以 get 當範例的測試改用 get_packageable，驗證 get 規則的測試改走狀態查詢路由或刪除」與 spec「The job service keeps collected log entries only for the current invocation」，把拿 `get` 當一般內部請求的入口與替身測試改成 `get_packageable`：
  - `apps/backend/tests/test_invocation_log_scope.py`：
    - `test_drop_entries_recorded_before_the_invocation`、`test_drop_entries_whatever_the_event_is` 的 `task_request`、`test_drop_entries_when_the_invocation_raises`，事件都改成 `{"op": "get_packageable", "job_id": MISSING_JOB_ID}`。
    - 第一個仍斷言回 `not_found`；第三個仍斷言 S3 的 `AccessDenied` 原樣往外拋（`get_packageable` 讀任務也經同一個 `repository.read_job_with_etag`）。
    - 字串事件 `"get"` 改成 `"get_packageable"`，它測的是「事件不是物件」。
    - 常數 `MISSING_JOB_ID` 的註解「要它的 get 回『任務不存在』」改成 `get_packageable`。
  - `apps/backend/tests/test_flow_fakes_lambda.py`：送給任務服務的事件都改成 `{"op": "get_packageable", "job_id": "gone"}`。
    - `test_call_the_job_service_entry` 仍斷言 `not_found`，而且只讀 `jobs/gone/gone_results.json`。
    - 節流、回應內容、逾時、巢狀節流各測試的斷言不變。
  - `apps/backend/tests/test_job_service_client_calls.py`：`workers.invoke_sync` 連線逾時設定測試送給假 client 的內容改成 `{"op": "get_packageable", "job_id": "j1"}`。這些測試只檢查 client 設定，內容不影響結果。

  驗證：在 devcontainer 執行 `PYTHONPATH=src uv run --no-sync python -m unittest tests.test_invocation_log_scope tests.test_flow_fakes_lambda tests.test_job_service_client_calls`，全部通過。

- [x] 1.3 依設計「以 get 當範例的測試改用 get_packageable，驗證 get 規則的測試改走狀態查詢路由或刪除」與 spec「The job service stores claimed results」的情境「Log a result that arrives after a status query failed the job」，修改 `apps/backend/tests/test_job_service_writes.py`：
  - **`test_log_a_result_that_arrives_after_a_status_query_failed_the_job`**：
    - 狀態查詢改成以 `flow_fakes.api_request` 組出 `GET /api/jobs/{job_id}` 的 HTTP 事件（`route_key` 是 `"GET /api/jobs/{job_id}"`，`path_parameters` 帶 `job_id`），經任務服務入口送出。
    - 斷言：
      - 回應是 HTTP 500，本文帶 `status: "failed"`、`result.elapsed_time` 是 485。
      - 保存的任務等於收斂後的任務。
      - 查詢本身沒有印 `job_result_ignored` 與 `job_result_failed`。
    - 之後送 `complete` 的斷言不變。
    - 說明文字同步改：docstring 的「狀態查詢（get）」改成 `GET /api/jobs/{job_id}`、「get 那次」改成「狀態查詢那次」；斷言訊息「只有 get 收斂時寫過一次」改成「只有狀態查詢收斂時寫過一次」。
  - **`test_print_nothing_for_the_errors_of_the_other_operations`**：`get_a_missing_job` 改成對不存在的任務送 `get_packageable`，docstring 列出的操作同步更新。
  - **`SPEC_UNRECOGNIZED_EVENTS`**：用 `get` 的三列照新的「Unrecognized requests」表換掉：
    - `"get"` 換成 `"get_packageable"`
    - `{"op": "get"}` 換成 `{"op": "get_packageable"}`
    - `{"op": "get", "job_id": 42}` 換成 `{"op": "get_packageable", "job_id": 42}`

    子測試名稱同步改，順序與 spec 相同。`{"op": "get", "job_id": "j1"}` 那一列在 2.1 移除 `get` 時才加：現在加的話，它會回 `not_found` 而不是 `bad_request`。

  驗證：在 devcontainer 執行 `PYTHONPATH=src uv run --no-sync python -m unittest tests.test_job_service_writes`，全部通過。

- [x] 1.4 依設計「spec 刪除 get 的範例列，由狀態查詢路由的既有情境承接」與「以 get 當範例的測試改用 get_packageable，驗證 get 規則的測試改走狀態查詢路由或刪除」，修改 `apps/backend/tests/test_job_service.py`：
  - **`SUCCESS_CASES`**：刪除 `processing_regular_job_with_deadline_ahead_for_get`、`processing_regular_job_past_deadline_for_get`。清單上方的註解「全部四列」改成「全部兩列」。
  - **`ERROR_CASES`**：刪除 `get_for_missing_job`、`get_for_processing_ai_job_with_unreadable_expires_at`。新的「Error codes」表剛好六列，全是 `get_packageable`，已經沒有「持續競爭」那一列，所以：
    - 清單上方的註解「除了「持續競爭」那一列以外的八列」改成「全部六列」。
    - 錯誤案例 dataclass 的 docstring 拿掉「（不含需要安排競爭的最後一列）」。
    - `test_report_a_rule_failure_as_an_error_code` 的 docstring「範例表前八列」改成「範例表全部六列」。
  - **`test_ask_client_to_retry_when_settlement_keeps_conflicting`**：刪除這個以 `get` 測 `unavailable` 的測試。其他地方已經測了同樣的結果：
    - 一般任務：`test_regular_job_expiry.py` 的同名測試經 `GET /api/jobs/{job_id}` 斷言 503、剛好 3 次嘗試、每次 ETag 不同。
    - AI 任務：`test_ai_job_state.py` 的 `test_status_returns_503_when_expiry_write_keeps_conflicting` 斷言 503 與任務維持處理中；嘗試次數由 `test_job_service.py` 的 `CONFLICT_CASES`（`ai_job_still_processing`，經 `get_packageable`）斷言。狀態查詢和 `get_packageable` 共用 `jobs/service.py` 的 `_converge_expired_job`。
    - `lose_every_settlement_write` 仍給 `get_packageable` 的競爭測試用，保留。
    - 刪除後若有常數或輔助函式不再被使用，一併刪除。
  - **`test_do_not_catch_unexpected_errors`**：只測 `get_packageable`。
  - **其他說明文字**：
    - 模組 docstring 的「成功結果：get 與 get_packageable 回傳 ok 與收斂之後保存的任務文件，逾期的處理中任務先被收斂成失敗再回傳」改成只描述 `get_packageable` 對已完成的任務回傳保存的任務文件；逾期的處理中任務在 `get_packageable` 是規則失敗（`not_ready`），已寫在「規則失敗」那一項。
    - 成功與錯誤案例 dataclass 的 `op` 欄位註解「get 或 get_packageable」改成只有 `get_packageable`。
  - **`UNRECOGNIZED_EVENTS`**：用 `get` 的三列照新表換成 `get_packageable`：
    - `("string_instead_of_object", "get")` 的事件改成 `"get_packageable"`，名稱不變。
    - `("get_without_job_id", {"op": "get"})` 改成 `("get_packageable_without_job_id", {"op": "get_packageable"})`。
    - `("get_with_numeric_job_id", {"op": "get", "job_id": 42})` 改成 `("get_packageable_with_numeric_job_id", {"op": "get_packageable", "job_id": 42})`。
  - **`EXTRA_UNRECOGNIZED_EVENTS`**：改完之後剛好是下面 19 筆，順序照列：

    | 名稱 | 事件 | 改了什麼 |
    | --- | --- | --- |
    | `null_event` | `None` | 不變 |
    | `list_event` | `[{"op": "get_packageable", "job_id": OTHER_JOB_ID}]` | `get` 改成 `get_packageable` |
    | `number_event` | `42` | 不變 |
    | `true_event` | `True` | 不變 |
    | `null_op` | `{"op": None, "job_id": OTHER_JOB_ID}` | 不變 |
    | `missing_op` | `{"job_id": OTHER_JOB_ID}` | 不變 |
    | `op_in_other_case` | `{"op": "GET_PACKAGEABLE", "job_id": OTHER_JOB_ID}` | `"GET"` 改成 `"GET_PACKAGEABLE"` |
    | `empty_op` | `{"op": "", "job_id": OTHER_JOB_ID}` | 不變 |
    | `list_op` | `{"op": ["get_packageable"], "job_id": OTHER_JOB_ID}` | `["get"]` 改成 `["get_packageable"]` |
    | `object_op` | `{"op": {"name": "get_packageable"}, "job_id": OTHER_JOB_ID}` | `"get"` 改成 `"get_packageable"` |
    | `numeric_op` | `{"op": 1, "job_id": OTHER_JOB_ID}` | 不變 |
    | `true_op` | `{"op": True, "job_id": OTHER_JOB_ID}` | 不變 |
    | `null_job_id` | `{"op": "get_packageable", "job_id": None}` | `get` 改成 `get_packageable` |
    | `true_job_id` | `{"op": "get_packageable", "job_id": True}` | 同上 |
    | `zero_job_id` | `{"op": "get_packageable", "job_id": 0}` | 同上 |
    | `float_job_id` | `{"op": "get_packageable", "job_id": 1.5}` | 同上 |
    | `list_job_id` | `{"op": "get_packageable", "job_id": [OTHER_JOB_ID]}` | 同上 |
    | `object_job_id` | `{"op": "get_packageable", "job_id": {"id": OTHER_JOB_ID}}` | 同上 |
    | `get_packageable_with_package_id_only` | `{"op": "get_packageable", "package_id": OTHER_JOB_ID}` | 不變 |

    - **刪掉的三筆**：`get_packageable_without_job_id` 和 `get_packageable_with_numeric_job_id` 已經在 `UNRECOGNIZED_EVENTS`；`get_packageable_with_null_job_id` 和改寫後的 `null_job_id` 相同。
    - **`op_in_other_case`、`list_op`、`object_op` 一定要改**：移除之後 `get` 本來就不認得，用 `get` 的變形不論程式對不對都會回 `bad_request`，測不出「把 `op` 轉小寫」或「拆開只有一個元素的清單」這類錯誤；改用 `get_packageable` 的變形，移除前後都能測到。
    - 清單上方的註解「以及 get_packageable 缺少任務 ID、帶了別的欄位名稱」改成「以及 get_packageable 只帶了別的欄位名稱」。

  驗證：在 devcontainer 執行 `PYTHONPATH=src uv run --no-sync python -m unittest tests.test_job_service tests.test_regular_job_expiry tests.test_ai_job_state`，全部通過；agent 審閱，確認刪掉的每一筆在設計的對照表裡都有對應的測試。

## 2. 移除 get 操作（Python patch 3.0.3 → 3.0.4）

- [x] 2.1 [after: 1.1, 1.2, 1.3, 1.4] 依設計「移除內部 API 的 get 操作，保留 jobs.service.get」與「get 改回 bad_request，不留相容處理」，以及 spec「The job service answers internal requests」，移除內部 API 的 `get`：
  - **`apps/backend/src/jobs/api.py`**：
    - 刪除 `_answer` 的 `JobServiceOperation.GET` 分支、`_get` 與 `_GET_ERRORS`（連同它上方的註解）。
    - 模組 docstring：刪除 `{"op": "get", ...}` 那一項；「規則失敗」那一項的「寫入或逾期收斂一直被搶先」改成「寫入一直被搶先」。逾期收斂一直被搶先時回 `unavailable` 的只有 `get`，`get_packageable` 改回 `not_ready`。
    - `_ERROR_DETAILS` 裡 `UNAVAILABLE` 的註解「條件寫入（逾期收斂、建立、確認派送、拒絕派送、認領）」拿掉「逾期收斂」。
    - `handle_request` docstring 的操作清單改成八個。
  - **`apps/backend/src/jobs/client.py`**（只改 docstring）：`_restore_packageable_error` 的「unavailable 只有 get 會回，get_packageable 不會，所以這裡不還原它」改成「get_packageable 不會回 unavailable（連續被搶先時改回 not_ready），所以這裡不還原它」。
  - **`apps/backend/src/data_models.py`**：
    - 刪除 `JobServiceOperation.GET` 與類別 docstring 裡 `GET` 那一行的說明。
    - `JobServiceErrorCode` 的說明不必改，它本來就沒有提到 `get`。
  - **只改 docstring**（行為不變）：
    - `apps/backend/src/jobs/__init__.py`：「九個操作：get、get_packageable、…」改成八個操作。
    - `apps/backend/src/job_service_app.py`：模組 docstring 的「打包服務同步呼叫的 get 與 get_packageable」改成「打包服務同步呼叫的 get_packageable」（打包服務從來沒送過 `get`）；`lambda_handler` docstring 的「（get、get_packageable 與寫入操作、save_extraction_log）」拿掉 `get`。
  - **`jobs.service.get` 不動**。
  - **測試**：
    - `test_job_service_writes.py` 的 `SPEC_UNRECOGNIZED_EVENTS` 加上 `{"op": "get", "job_id": "j1"}`，位置照新表（不印 `job_result_ignored`），全表 22 列；寫著列數的註解與 docstring（例如「全部 21 種請求」）同步改成 22。
    - `test_job_service.py` 的 `UNRECOGNIZED_EVENTS` 加上 `("get_job", {"op": "get", "job_id": OTHER_JOB_ID})`。`OTHER_JOB_ID` 是 `"j1"`，測試事先放了這個已完成的任務，移除前這一筆會回成功，所以能確認 `get` 真的被拒絕。
    - 同一檔清單上方的註解「範例表「Unrecognized requests」的全部七列」其實只是表的一部分（完整的表由 `test_job_service_writes.py` 的 `SPEC_UNRECOGNIZED_EVENTS` 逐列測），改成「範例表「Unrecognized requests」裡的八列」；`test_reject_the_unrecognized_requests_in_the_spec` 的 docstring「七種請求」改成「八種請求」。

  驗證：
  - 在 devcontainer 的 `apps/backend` 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`，全部通過；`uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 沒有問題。
  - `grep -rnE 'JobServiceOperation\.GET\b|_GET_ERRORS|def _get\(' apps/backend/src` 沒有結果。
  - 在主目錄執行下面的指令，列出 `apps/backend/src` 裡提到 `get` 這個字、但不是 `.get(` 方法呼叫的地方：

    ```bash
    grep -rnw 'get' apps/backend/src | grep -v '\.get('
    ```

    剩下的每一處都是在說 `jobs.service.get` 函式或 `dict.get`：`jobs/service.py` 的 `def get`、`jobs/errors.py` 的 `JobConflictError` 說明、`routes/jobs.py` 的模組 docstring、`router.py` 的 `dict.get` 註解。2026-12-19 執行時另外還有 `data_models.py`、`job_service_app.py`、`router.py` 的內部請求範例、`jobs/__init__.py`、`jobs/api.py`、`jobs/client.py` 共 10 處，都要在 1.1 與本任務改掉。
  - `grep -rn '"op": "get"' apps/backend/tests` 只剩 2.1 新增的兩筆 `bad_request` 事件。

- [x] 2.2 [after: 2.1] 依設計「移除內部 API 的 get 操作，保留 jobs.service.get」，讓文件與程式一致：
  - **`apps/backend/CLAUDE.md`**：
    - 「路由層」的 `src/job_service_app.py` 與「服務入口的事件分流」的操作清單改成八個。
    - 「任務服務 `jobs/`」開頭的「九個操作」與 `src/jobs/api.py` 條目：刪除 `get` 那一項，操作數改成八個。
    - 錯誤代號表：`not_found`、`malformed`、`unavailable` 那幾列「會回它的操作」拿掉 `get`；`malformed` 改成「除了 `save_extraction_log` 以外的七個操作」。
    - 表下的說明不再寫「讀取類只有 `get` 會回 `unavailable`」，改成讀取類的 `get_packageable` 不會回 `unavailable`。
    - `src/jobs/api.py` 條目底下的回應說明：「`get` 與 `get_packageable` 是收斂之後保存的內容」改成只有 `get_packageable`；「`op` 不是上面九個之一」改成「上面八個之一」。
    - 「共用基礎設施」`src/data_models.py` 的 `JobServiceOperation` 成員清單改成八個（原文寫「共九個」）。
    - 在 `src/jobs/api.py` 條目寫一句：後端 3.0.4（change `remove-unused-job-service-get`）移除了沒有呼叫者的 `get`，送 `get` 會得到 `bad_request`；狀態查詢仍直接呼叫 `jobs.service.get`。
    - 提到 `jobs.service.get`（函式）的段落不改。
  - **三份 README**（`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`），英文版同步：
    - 目錄樹的 `job_service_app.py` 註解：「get／get_packageable 讀取」（英文版「get / get_packageable for reading」）改成只有 `get_packageable`。
    - 目錄樹的 `jobs/api.py`、`data_models.py` 註解：操作清單拿掉 `get`、數量改成八個。
    - 「Lambda 函式設定」（英文版是「Lambda Function Configuration」）表格裡任務服務那一列：操作清單拿掉 `get`、數量改成八個。
  - **`contracts/job/README.md`**：「要改既有操作的回應形狀時」那一條不再拿 `get` 當例子，改成「另開新操作，不直接改既有操作的回應」。
  - **不改**：`infra/README.md` 的歷史描述照實保留。

  驗證：在主目錄執行下面兩個指令，逐處檢查結果：

  ```bash
  grep -n -e '九個' -e 'nine' apps/backend/CLAUDE.md apps/backend/README.md apps/backend/docs/README_zh-TW.md apps/backend/docs/README_en-US.md contracts/job/README.md
  grep -n -w 'get' apps/backend/CLAUDE.md apps/backend/README.md apps/backend/docs/README_zh-TW.md apps/backend/docs/README_en-US.md contracts/job/README.md | grep -v '\.get('
  ```

  - 第一個指令剩下的每一處都和任務服務的操作數無關，例如 `jobs/errors.py` 的九個具名例外、`CallFailureKind` 的九個種類。
  - 第二個指令剩下的每一處都是在說 `jobs.service.get` 函式，或用過去式寫明 `get` 已移除。
  - agent 審閱三份 README 的內容一致。

- [x] 2.3 依設計「版號 bump 到 3.0.4（Python patch）」，在 devcontainer 的 `apps/backend` 執行 `uv version --bump patch`，`pyproject.toml` 與 `uv.lock` 的專案版號都變成 `3.0.4`。

  驗證：`PYTHONPATH=src uv run --no-sync python -m unittest tests.test_build_config_versions` 通過；`git diff` 只有兩個檔案的版號那一行改變。

- [x] 2.4 [after: 2.1, 2.2, 2.3] 在 devcontainer 做合併前的整體確認，包括 spec「Regular jobs end at their deadline」只改了文字（讀取入口不再列 `get`）、規則不變：
  - **Python**：`apps/backend` 的全部單元測試、`ruff check`、`ruff format --check` 都通過。其中「Regular jobs end at their deadline」的測試（`tests/test_regular_job_expiry.py`）不需要改程式就照常通過。
  - **Go**：`apps/backend-go` 的 `go test ./...` 照常通過。Go 沒有 `get`，`examplesNotSentByGoClient` 也不必改。
  - **Spectra**：在主目錄執行 `spectra validate remove-unused-job-service-get` 通過。

  驗證：三項指令的輸出都沒有失敗，結果記在本任務下方。

  **確認紀錄（2026-12-19，devcontainer）**：

  - **Python**：`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 跑 756 個測試，全部通過；`test_regular_job_expiry` 的 8 個測試沒改程式就照常通過；`ruff check .` 與 `ruff format --check .` 都沒有問題。
  - **新測試確實能抓到 `get`**：把 `src` 換回改動前（`HEAD`）的版本，`test_job_service` 與 `test_job_service_writes` 剛好只有兩筆 `get_job` 子測試失敗；換回改動後兩筆都通過。
  - **Go**：`apps/backend-go` 的 `go test ./...` 通過（go1.27.5）。這次沒有改任何 Go 檔案與 `contracts/job/operations.json`。
  - **Spectra**：`spectra validate remove-unused-job-service-get` 通過。

## 3. 上線

- [x] 3.1 [after: 2.4] 開 PR（本文寫 `Closes #185` 與 `Refs #69`），依 `/code-review high` 的結果修正後合併，然後確認正式部署：
  - **部署**：確認 Backend CD 建立 `backend-v3.0.4` 並部署成功。`prod-photo-resources` 的變更只有三支 Python 函式的映像，沒有 `Replacement: True`。
  - **正式確認**：做法見設計的 Migration Plan。以 Claude in Chrome 在正式 Web 送出一篇一般任務，等到完成後打包全部照片並下載。

  驗證：
  - 任務完成、打包完成，ZIP 可以下載。
  - 以 `naver-readonly` 查任務服務日誌群組 `/aws/lambda/prod-photo-resources-python-jobs` 部署之後的紀錄，沒有錯誤。
  - 結果與 PR 編號記在本任務下方。

  **上線紀錄（2026-12-19 UTC）**：

  - **PR 與審查**：PR #189（`Closes #185`、`Refs #69`）。
    - `/code-review high` 沒有找到問題。
    - LKAIKit 判定沒有擋合併的問題，提了三個 🟢：tasks 1.4 把 `CONFLICT_CASES` 寫成在 `test_ai_job_state.py`（其實在 `test_job_service.py`），屬於文件寫錯事實，已在 `4340f97` 修正；另外兩個查證後不成立（它說可能沒用到的常數都還有使用處，說缺少的 `job_result_failed` 斷言測試裡已經有）。
    - CI 兩輪都全部通過，沒有行內討論串。09:43:29 以 squash 合併成 `44cfe68`，#185 由 PR 關閉。
  - **部署**：Backend CD（run 50472302329）成功，09:52:29 建立 `backend-v3.0.4`。`prod-photo-resources` 在 09:48:48–09:50:27 只更新了 `JobServiceFunction`、`PythonFunction`、`PackagerFunction` 三支函式，沒有資源被建立或刪除（沒有替換）。
  - **正式確認**（Claude in Chrome，正式 Web）：
    - 一般任務 `2284f795`，網址 `https://m.blog.naver.com/edament/224238392216`：任務服務冷啟動（Init Duration 3,192.62 ms），約 30 秒後 `completed`、23 張，狀態查詢每次都回 200。
    - 下載全部：打包 `d33f1958` 完成，`images.zip` 82,847,249 bytes（和 04、05、06 相同）；下載到本機的 ZIP 有 23 個檔案，`unzip -t` 沒有錯誤。
    - 以 `naver-readonly` 查部署完成（09:50:27）之後的日誌：任務服務 50 筆、打包服務 17 筆事件，沒有 `ERROR`、`Traceback`、`AccessDenied`、`job_result_ignored`、`job_result_failed`、`bad_request` 與逾時。

## 4. 進度記錄

- [x] 4.1 [after: 3.1] 依 roadmap 進度記在 issue 樹的做法：
  - **#185**：確認已由 PR 關閉；在 #185 留言寫出 PR、`backend-v3.0.4` 與部署日期。
  - **#69**：留言補一句「`get` 已在 #185 移除」。

  驗證：#185 已關閉並有完成留言；#69 有補充留言。

  **進度紀錄（2026-12-19 UTC）**：

  - **#185**：09:43:30 由 PR #189 關閉；已留言寫出 PR、`backend-v3.0.4`、部署時間與正式確認結果（issuecomment-7864992284）。
  - **#69**：已補一則留言，說明 `get` 已在 #185 移除（issuecomment-7864992539）。
  - **#75**：步驟表沒有列 #185，不需要更新。
