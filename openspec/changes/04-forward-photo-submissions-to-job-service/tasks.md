## 1. 照片函式改成轉送提交、拿掉 action（Python major 2.5.0 → 3.0.0）

- [x] 1.1 依設計「spec 以改名保留需求，只移除照片函式轉送打包的那一條」，以及 spec「Package requests accept job_id and optional indices」（原「Package action accepts job_id and optional indices」）「Package cache reuses existing ZIP for same job and indices」「Package status route returns current state」（原「Package status query returns current state」）「Async worker dispatch supports package type」「Package worker reports why a job cannot be packaged」「Packaging settles an expired regular job before checking it」「The packaging service reads jobs only through the job service」「The packaging service answers the package routes」，把打包相關測試改成直接打打包服務的路由，不經照片函式的 action。
  - **測試檔**：`apps/backend/tests/test_packaging_flow.py`、`tests/test_ai_packaging.py`、`tests/test_job_service_packaging.py`。
  - **改法**：凡是對照片函式送 `{"action": "package", ...}`、`{"action": "package_status", ...}` 的地方，改成經 `flow_wiring.Backend.handle_event_at` 送 `POST /api/packages` 或 `GET /api/packages/{package_id}` 給打包服務入口。
  - **斷言**：
    - 不變：回應碼、回應內容與 S3 狀態。
    - 原本斷言「照片函式以 `RequestResponse` 呼叫打包服務」的，改成斷言「照片函式沒有被呼叫」。
  - **涵蓋**：上列需求的情境。測試上方的 `spectra-scenario` 註解改成新的需求與情境名稱。

  驗證：
  - 在 devcontainer 執行 `python -m unittest tests.test_packaging_flow tests.test_ai_packaging tests.test_job_service_packaging tests.test_resource_routes` 通過。
  - 目前的程式不改也要通過（只改測試）。
- [x] 1.2 依同一個設計，以及 spec「The job status route reports the stored regular job」（原「Status query reports the stored regular job」）「Regular jobs end at their deadline」「Python can look up a stable AI extraction result」「The job service answers the job status route」「The job service answers internal requests」，把狀態查詢、逾期收斂與 AI 狀態的測試改成打任務服務的 `GET /api/jobs/{job_id}`。
  - **測試檔**：`tests/test_resource_routes.py`、`tests/test_regular_job_expiry.py`、`tests/test_ai_job_state.py`。
  - **改法**：對照片函式送 `{"action": "status", ...}` 的地方，改成經 `handle_event_at` 送給任務服務入口。
  - **涵蓋**：上列需求的情境，`spectra-scenario` 註解改成新名稱。
  - **只剩比對兩條路徑的測試**：例如 `test_resource_routes.py` 裡「路由與 action 回應相同」的比對，改成對照 spec 範例表的預期值。

  驗證：在 devcontainer 執行 `python -m unittest tests.test_resource_routes tests.test_regular_job_expiry tests.test_ai_job_state tests.test_job_service` 通過，目前的程式不改也要通過。
- [x] 1.3 依同一個設計與 spec「API routes reject malformed request bodies」（原「The photo function rejects malformed request bodies」），改寫 `tests/test_malformed_request_body.py`。
  - **對象**：每個範例都分別對任務服務的 `POST /api/photos`（帶有效的 `Idempotency-Key`）與打包服務的 `POST /api/packages` 送出，斷言兩者各自的 400 訊息，以及沒有 S3 呼叫、沒有任何 Lambda 呼叫。
  - **情境**：
    - Reject a body that is not a standard JSON object 的 12 列。
    - Reject a lone surrogate anywhere in the body 的 5 列。
    - Accept text with a valid surrogate pair（打包服務回 404）。
    - Treat an empty body as an empty object 的 3 列。
  - **原本對照片函式的案例**：一併移除，其中 404 的案例移到 1.4 的新測試。
  - **`\u` 跳脫**：測試資料保留原樣的 `\ud800` 文字（六個字元），寫完以 `grep -c 'ud800'` 確認數量。

  驗證：在 devcontainer 執行 `python -m unittest tests.test_malformed_request_body` 通過，目前的程式不改也要通過。
- [x] 1.4 [after: 1.1, 1.2, 1.3] 依設計「照片函式把 POST /api/photos 原樣轉給任務服務」「轉送以同步呼叫進行，只有節流回 503」「舊頁面的拒絕訊息由任務服務回答」，以及 spec「The photo function forwards regular job submissions to the job service」（原「Python accepts regular extraction jobs asynchronously」）「The photo function keeps collected log entries only for the current invocation」「Both kinds of photo jobs use the same routes and deadline」，改寫照片函式。
  - **`apps/backend/src/routes/photos.py`**：`handle_photos` 只做轉送：
    - 以 `workers.invoke_sync` 呼叫 `JOB_SERVICE_FUNCTION_NAME`，讀取逾時 15 秒。
    - 檢查回應的 `statusCode`。
    - 被節流回 503。
    - 印 `submission_forward`。
  - **`apps/backend/src/app.py`**：查到路由後不再讀本文，直接把事件與 context 交給 handler；未知路徑照舊回 404。
  - **刪除**：`tests/test_package_forwarding.py`（它測的轉送已不存在）。
  - **新增 `tests/test_photo_submission_forward.py`**，涵蓋轉送需求的六個情境：
    - Submit a blog URL through the photo function（經 flow fakes 接上真的任務服務入口，斷言 `parser`、`expires_at` 與派送事件）。
    - Ask pages that still send an action to reload 的 4 列。
    - Forward a body without reading it。
    - Report a busy job service。
    - End the invocation when the forward fails 的 5 列。
    - Return 404 for an unknown path without parsing the body。
  - **其他測試**：
    - 改寫 `tests/test_invocation_log_scope.py`，涵蓋 log 範圍需求的兩個情境。
    - 改寫 `tests/test_extraction_flow.py` 中經照片函式提交的部分，改用轉送後的提交（帶 `Idempotency-Key`）。
    - 新增 photo-jobs 兩個情境的測試，放在 `tests/test_photo_submission_forward.py`。

  驗證：在 devcontainer 執行完整的 `python -m unittest`，以及 `ruff check`、`ruff format --check`，全部通過。
- [x] 1.5 [after: 1.4] 依設計「移除照片函式不再使用的程式，保留路由骨架給 06」與 spec「Packaging service loads no extraction code」：
  - **刪除**：
    - `data_models.PhotoAction`。
    - `jobs.service.create`（`REGULAR_JOB_LIFETIME_SECONDS` 保留）。
    - `apps/backend/src/packager/client.py`。
  - **註解**：模組註解中提到 action、`packager.client`、照片函式讀寫任務的說法一併改寫，例如 `routes/packages.py`、`routes/job_responses.py`、`packager_app.py`、`job_service_app.py` 的檔頭。
  - **邊界測試**：`tests/test_architecture_boundaries.py` 新增「照片函式入口的匯入鏈不含 `jobs.service`、`jobs.repository`、`packager` 底下任何模組與 `request_body`」，違反時列出模組。

  驗證：
  - 暫時在 `routes/photos.py` 加一行 `import packager.service`，確認新測試失敗（確認後移除）。
  - 在 devcontainer 執行完整的 `python -m unittest`、`ruff check`、`ruff format --check`，全部通過。
- [x] 1.6 [after: 1.5] 依設計「版號、回復下限與文件」：
  - **版號**：在 `apps/backend` 執行 `uv version --bump major`，得到 3.0.0。
  - **`apps/backend/CLAUDE.md`**：
    - 照片函式只剩擷取 worker 與轉送。
    - `submission_forward` 紀錄。
    - 已移除的模組。
    - 「#69 要另外處理的事」中屬於這一步的標成已完成。
  - **`apps/backend/README.md`**：API 一節改列五條路由、不再列 action。
  - **`apps/backend/tests/api.http`**：改成五條路由的範例。
  - **`infra/README.md`**：「回復的下限」加上 Web 不能回到 `web-v1.9.0` 之前的一列，以及 Python 3.0.0 的回復方式與 05 部署後的限制。

  驗證：
  - 在 devcontainer 執行 `uv sync --locked` 與 `python -m unittest tests.test_build_config_versions` 通過。
  - 內容審閱：文件提到的路由、事件、模組與 1.4、1.5 完成後的程式一致。

## 2. 演練、合併門檻與上線

- [ ] 2.1 [after: 1.6] 在測試環境演練，做法見設計「演練、合併門檻與上線」。
  - **部署**：以 Deploy Test 部署分支，執行 `gh workflow disable deploy-test.yml`。
  - **操作**：用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成：
    - 一般任務與 AI 任務。
    - 相簿、全部下載（ZIP 只存到 scratchpad）。
    - 一篇不存在的文章。
    - 在同一個分頁以 `fetch` 送 `{"action": "status", "job_id": <剛才的任務>}` 到 `POST /api/photos`。
  - **紀錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在本任務下方，並加記：
    - 照片函式 `submission_forward` 的 `duration_ms`（冷熱各一次）。
    - 任務服務冷啟動時處理 `POST /api/photos` 的 Init Duration 與 Duration（02 設計的門檻：超過 5 秒時，在這個 change 調高任務服務的逾時（模板），派送的 `read_timeout` 跟著調整，再重新演練）。
  - **遮蔽**：紀錄中的帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。

  驗證：
  - 兩種任務都 `completed`、打包完成。
  - 一般任務的 `expires_at` 是 `created_at` 加 480。
  - 帶 `action` 的請求得到 400 與「這次送出的內容無法處理，請重新整理頁面後再試一次。」。
  - 照片函式沒有 `submission_forward` 的失敗。
  - 任務服務的 `job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。
- [ ] 2.2 [after: 2.1] 依設計「合併前以 legacy_action_request 確認舊頁面已經走完」，在 PR 合併前以 `naver-readonly` 唯讀查正式環境照片函式的日誌群組：以 Logs Insights 查 `event = "legacy_action_request"`，以 UTC 日為單位計數並依 `action` 分組，範圍是 03 上線之後、日誌保留期內的每一天。

  沒過門檻就不合併，隔天再查；03 上線滿 14 天仍沒過就回報擁有者。

  驗證：
  - 03 已上線至少 3 天，而且最近連續 3 天每天都是 0 筆。
  - 每天的筆數與 `action` 分布寫在本任務下方，帳號 ID 遮蔽。
- [ ] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`，註明這是 API 的破壞性變更與回復下限），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **合併前**：比照 `infra/README.md` 的發版檢查清單，預覽 `prod-photo-resources` 的變更清單。
  - **部署**：Backend CD 建立 `backend-v3.0.0`；執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 在正式 Web 各送一篇一般任務與 AI 任務，都 `completed`。
    - 以 `curl` 送一次 `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000000"}` 到正式 `POST /api/photos`，得到 400 與重新整理的訊息。
    - 部署後到確認時：
      - 照片函式日誌群組的 `submission_forward` 沒有持續的失敗。
      - 任務服務的三個訊號沒有異常：`job_result_ignored`（`op = "complete"` 且 `expired` 或 `not_processing` 加 `status = "failed"`）、`job_result_failed`、`Throttles`／`Errors`／`AsyncEventsDropped`。

  驗證：
  - 變更清單只有三支函式的映像，沒有 `Replacement: True`。
  - 確認紀錄寫在本任務下方。

## 3. 進度記錄

- [ ] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 04 已完成：
  - action 已拿掉、提交由任務服務決定、一般任務期限 8 分鐘。
  - 2.2 的門檻數字。
  - `submission_forward` 的耗時。
  - 05 要注意的事：平台 patch 只換 `POST /api/photos` 的整合對象與呼叫權限，行為不變；06 才收回照片函式的權限。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。
