## 1. 兩個入口每次呼叫開始時清空 log list

- [x] 1.1 新增 `apps/backend/tests/test_invocation_log_scope.py`，在修改入口之前先寫好 spec 兩條需求「The photo function keeps collected log entries only for the current invocation」與「The packaging service keeps collected log entries only for the current invocation」的四個情境測試，依 design「測試以同一個行程模擬執行環境被重複使用」的做法：
  - **涵蓋的情境**：
    - `backend-api-routes / Do not carry entries across invocations`：範例表 `earlier invocations` 的四種前面的呼叫各跑一個 `subTest`，每個 `subTest` 都重新呼叫 `install_backend_fakes(self)` 並清空 log list。
    - `backend-api-routes / Store only the worker's own entries in the extraction log`。
    - `backend-image-packaging / Do not carry entries across invocations`：範例表 `earlier invocations` 的兩種前面的呼叫各跑一個 `subTest`。
    - `backend-image-packaging / Store only the worker's own entries in the package log`。
  - **事件組法**：
    - 照片函式用 `Backend.request`；找不到路由的請求用 `path="/api/unknown"`；缺右大括號的 body 先以 `flow_fakes.api_request` 組出事件，再換掉 `event["body"]`，以 `backend.handle_event` 送入。
    - 打包服務以 `packager_app.lambda_handler(event, flow_wiring.packager_context())` 直接呼叫。
    - 已完成、至少一張圖片的任務沿用 `tests/test_packaging_flow.py` 的 `seed_completed_job`（可直接匯入或照它的寫法），實作時先讀過再照做。
    - 照片函式的測試不使用 `package`、`package_status` 請求（理由見 design）。
  - **斷言**：
    - 「沒有紀錄提到某個識別碼」：把每筆紀錄以 `json.dumps(entry, ensure_ascii=False)` 轉成文字後檢查不含該識別碼。
    - 「筆數相同」：另外在清空後只送 job B 的 `status`，取得基準筆數再比較。
    - worker 的 log 檔以 `backend.s3.read_json` 讀 `jobs/{id}/{id}_logs.json`，斷言 `job_id` 欄位與 `logs` 至少一筆。
  - **寫法**：
    - 每個測試開始時呼叫 `helper.clear_logs()`，並以 `self.addCleanup(helper.clear_logs)` 在結束時再清一次。
    - 每個測試方法上方加 `# spectra-scenario: <capability> / <scenario>`；有範例表的再加一行 `# spectra-scenario: <capability> / <scenario> / earlier invocations`。
    - 每個常數各自寫正體中文註解。不修改 `tests/flow_fakes.py` 與 `tests/flow_wiring.py`。
  - **驗證**：在 devcontainer 的 `apps/backend`，先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`，再執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests -p test_invocation_log_scope.py`。修改入口之前的預期結果要記進這個任務底下：
    - 兩個「Do not carry entries across invocations」測試失敗：照片函式四個 `subTest` 都找得到 job A 的 `job_id`；打包服務兩個 `subTest` 分別找得到 package P 與 `worker_event_ignored`。
    - 兩個「Store only the worker's own entries」測試通過。worker 開始時本來就會清空，這兩個測試是回歸看守。
  - **修改入口前的實際結果**（2026-12-11，devcontainer）：`Ran 4 tests`，`FAILED (failures=6)`，6 個失敗都是 `subTest`，`ruff check`、`ruff format --check` 都通過。
    - 照片函式 `test_do_not_carry_entries_across_invocations` 的 4 個 `subTest` 都失敗在「沒有紀錄提到任務 A 的 job_id」；只送 job B 的 `status` 時的基準是 4 筆：
      - `three_status_requests`：12 筆提到 job A，共 16 筆
      - `malformed_body`：2 筆提到 job A，共 6 筆
      - `unknown_route`：1 筆提到 job A，共 5 筆
      - `package_worker_event`：2 筆提到 job A，共 6 筆
    - 打包服務 `test_do_not_carry_entries_across_invocations` 的 2 個 `subTest` 都失敗：
      - `request_package`：沒有紀錄提到 job A，失敗在「沒有紀錄提到 package P」，找到 1 筆「已建立打包任務: <P>，準備非同步呼叫 worker」
      - `ignored_photos_worker_event`：失敗在「沒有紀錄提到 job A」，找到 1 筆帶 job A 的 `worker_event_ignored` 紀錄
    - `test_store_only_the_workers_own_entries_in_the_extraction_log`、`test_store_only_the_workers_own_entries_in_the_package_log` 通過（回歸看守）。兩者另外斷言 log 檔至少有一筆提到 worker 自己的識別碼，避免 log 檔是空的時「不含別人的識別碼」也會通過。
- [x] 1.2 [after: 1.1] 依 design「兩個 Lambda 入口在每次呼叫開始時清空 log list」，讓兩個入口的第一個動作都是 `helper.clear_logs()`，在記下任何紀錄之前執行：
  - **照片函式**：`apps/backend/src/app.py` 的 `lambda_handler` 在 `helper.debug_print(f"Event: {event}")` 之前清空，所有事件都經過這一步。
  - **打包服務**：`apps/backend/src/packager_app.py` 的 `lambda_handler` 在判斷 `_async_worker` 之前清空；需要時新增 `import helper`。
  - **docstring**：兩個入口的「處理順序」說明補上清空這一步。
  - **說明文字**：`apps/backend/src/helper.py` 的 `_logs` 註解與 `clear_logs` docstring 改成「每次 Lambda 呼叫開始時由入口清空，worker 開始時也會清空」；三個收集函式的行為不改。
  - **worker**：依 design「worker 開始時的清空保留」，兩個 worker 開始時的 `helper.clear_logs()` 不動。
  - **驗證**：
    - 1.1 的四個測試全部通過。
    - 同一個指令以 `-p` 分別再跑 `test_extraction_flow.py`、`test_packaging_flow.py`、`test_helper_log_event.py`、`test_workers.py`、`test_malformed_request_body.py`，全部通過。
    - `git diff --stat -- apps/backend/src` 只列出 `app.py`、`packager_app.py`、`helper.py`。

## 2. 文件與版號

- [x] 2.1 [after: 1.2] 更新 `apps/backend/CLAUDE.md`，讓文件和程式一致：
  - 路由層 `src/app.py`、`src/packager_app.py` 兩行，以及 `src/helper.py` 那一行，寫明「每次呼叫開始時先清空 log list，worker 開始時也會清空，所以寫進 S3 的 log 檔只有這次 worker 執行的紀錄」。
  - 「路由分派流程（`src/app.py:lambda_handler`）」在第 1 步之前補上清空 log list 這一步，原本的編號依序調整。
  - 三份 README 不改：它們只寫「log 收集」，不涉及清空時機。
  - **驗證**：內容檢查。`grep -n "clear_logs\|清空 log list" apps/backend/CLAUDE.md` 找得到上述三處與分派流程；每處的說法和 1.2 的程式一致。
- [x] 2.2 後端版號升為 2.1.5（patch）：在 `apps/backend` 執行 `uv version --bump patch`，`pyproject.toml` 與 `uv.lock` 都變成 `2.1.5`。
  - **驗證**：`grep -n '^version' apps/backend/pyproject.toml` 顯示 `2.1.5`；devcontainer 內 `-p test_build_config_versions.py` 通過。

## 3. 完整驗證

- [x] 3.1 [after: 1.2, 2.1, 2.2] 在 devcontainer 的 `apps/backend`（先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`）跑完整檢查：
  - **指令**：
    - `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`
    - `uv run --no-sync ruff check .`
    - `uv run --no-sync ruff format --check .`
    - 在專案根目錄執行 `spectra coverage clear-debug-logs-per-invocation`
  - **驗證**：三個指令都以結束碼 0 結束；測試數量比修改前的 314 多出新增的測試；`spectra coverage` 顯示 4 個情境都有測試註記、0 個缺漏。結果與測試數量記在這個任務底下。
  - **結果**（2026-12-11，devcontainer，1.2、2.1、2.2 都完成之後執行）：
    - `unittest`：`Ran 318 tests`、`OK`，結束碼 0；比修改前的 314 多出新增的 4 個測試
    - `ruff check .`：`All checks passed!`，結束碼 0
    - `ruff format --check .`：`52 files already formatted`，結束碼 0
    - `spectra coverage`：`annotated: 6, excluded: 0, missing: 0`，結束碼 0。6 筆是 4 個情境，加上兩個「Do not carry entries across invocations」的 `earlier invocations` 範例
    - 1.2 另外跑了 `test_architecture_boundaries.py`（32 個測試通過），確認 `packager_app.py` 新增 `import helper` 後，打包服務的匯入鏈仍不含 `extraction`、`playwright`

## 4. 部署後驗收

- [x] 4.1 [after: 3.1] 合併並由 Backend CD 把後端 2.1.5 部署到正式環境後，主對話確認部署結果，並以 `curl` 對正式 API 送出對照請求：
  - **部署**：`gh run list --workflow "Backend CD"` 中這次合併的 run 是 `success`，部署正式環境的 job 也是 `success`；`backend-v2.1.5` release 存在，tag 指向合併 commit。
  - **網址**：`https://<API_GATEWAY_ID>.execute-api.<AWS_REGION>.amazonaws.com/default/api/photos`，兩個值只從 `apps/backend/.env` 讀取。輸出時不印出 API ID，也不讀取 `.env` 裡的 AWS 金鑰。
  - **對照請求**（都不會改動任何資料）：
    - `{"action": "download"}` → HTTP 400 `{"error": "缺少 blog_url 參數"}`
    - `{"action": "zip"}` → HTTP 400 `{"error": "未知的 action: zip"}`
  - **驗證**：
    - 部署與 release 如上。
    - 兩個對照請求的狀態碼與 `error` 文字符合；回應本文能以 UTF-8 嚴格解碼，也是合法 JSON。
    - #115 已經關閉。
  - log list 只在記憶體裡，正式環境無法從外部觀察；清空的行為以 1.1、1.2、3.1 的測試結果為準。
  - **驗收紀錄**（2026-12-11，台北時間）：
    - 部署：PR #119 於 22:39:11 合併（merge commit `b1c1704`）；Backend CD（run 48804833288）於 22:47:06 完成，`Build image`、`Deploy to production`（22:45:20）、`Release Notes & GitHub Release` 三個 job 都是 `success`；`backend-v2.1.5` 於 22:47:01 發布，tag 指向 `b1c1704`。
    - 22:47 以 `curl --data-raw` 對正式 API 送出兩個對照請求（網址依上面的組法，輸出時未印出 API ID，也沒有讀取 AWS 金鑰），都符合預期：

      | 請求內容 | 回應 |
      | --- | --- |
      | `{"action": "download"}` | HTTP 400 `{"error": "缺少 blog_url 參數"}` |
      | `{"action": "zip"}` | HTTP 400 `{"error": "未知的 action: zip"}` |

    - 兩個回應的本文都能以 UTF-8 嚴格解碼，也都是合法 JSON。
    - #115 於 22:39:12 由 PR #119 合併時自動關閉。
