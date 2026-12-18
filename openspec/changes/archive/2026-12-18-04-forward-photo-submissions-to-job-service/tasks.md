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

- [x] 2.1 [after: 1.6] 在測試環境演練，做法見設計「演練、合併門檻與上線」。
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
  **演練紀錄（UTC 2026-12-18 12:57–13:01，分支 `5eeffaa`；帳號 ID、API 主機、bucket 名稱與 ARN 遮蔽，預先簽名網址不記錄）**：

  - **部署**：Deploy Test run 50298439345（輸入 `feat/forward-photo-submissions-to-job-service`，解析為 `5eeffaa`）成功：建置映像 12:48:01–12:50:15、部署 12:50:23–12:55:54；三支 Python 函式（`test-photo-resources-python-photo-parser`、`-python-jobs`、`-python-packager`）都是 `Successful`，CodeSha256 相同（`b382d88c…`）。之後執行 `gh workflow disable deploy-test.yml`（狀態 `disabled_manually`），合併後恢復。模板沒有改，所以沒有另外用分支模板更新 stack。
  - **Web 的來源**：本機 vite 開發伺服器缺 LeoKit 套件（`node_modules/@leoho0722` 不存在）而無法載入，改用和 03 演練相同的本機 preview 容器 `naver-web-test-preview`（`http://localhost:4173/app`）。它的建置是 12-16 23:58（本地時間）的 `apps/web` 1.9.0，之後 `apps/web` 只改過測試檔；建置指向測試 API（`<api>`），送 `Idempotency-Key`、用 `/api/jobs` 與 `/api/packages`，程式裡沒有 `action`。
  - **Web 操作**（Claude in Chrome；下載網址在頁面內換成 `#zip-ready`，ZIP 只在頁面內讀取，擁有者的下載資料夾沒有新增 ZIP）：
    1. 一般任務 `8ab80d4c`（冷），網址 `https://m.blog.naver.com/edament/224238392216`：`POST /api/photos` 202，6,446 ms；202 之後約 9.5 s `completed`、23 張（輪詢 3 次，91–106 ms）。打包全部：`POST /api/packages` 1,589 ms，約 8.7 s 後完成，ZIP 23 個檔案、82,847,249 bytes。
    2. AI 任務 `ddd6fe07`，網址 `https://m.blog.naver.com/danharutravel/224192039897`：`POST /api/photos/agent` 202，1,104 ms；202 之後約 6.2 s `completed`、8 張（輪詢 2 次，86–103 ms）。打包全部：`POST /api/packages` 523 ms，約 3.6 s 後完成，ZIP 8 個檔案、2,920,114 bytes。
    3. 不存在的文章 `6489ed55`（一般任務，熱），網址 `https://blog.naver.com/edament/999999999999`：`POST /api/photos` 202，399 ms；約 6.2 s `completed`、34 張（Naver 對不存在的文章編號顯示部落格的其他文章，和 02、03 演練相同，既有行為）。
    4. 舊頁面的請求：同一個分頁以 `fetch` 送 `{"action": "status", "job_id": "8ab80d4c-…"}`（`Content-Type: application/json`，不帶 `Idempotency-Key`）到 `POST /api/photos`：HTTP 400，本文 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`，177 ms；瀏覽器讀得到狀態碼與本文（CORS 放行），回應不帶 `Cache-Control`；任務 `8ab80d4c` 之後仍是 `completed`，沒有改動。
    5. 錯誤訊息：部落格首頁 `https://blog.naver.com/edament` 由 Web 在送出前擋下，畫面顯示「請貼上單篇 Naver Blog 文章的網址」，沒有送出任何 API 請求。
    - 截圖：每一步都截圖檢視（輸入頁、處理中、兩個相簿、兩個「打包好了！」對話框、首頁網址的錯誤訊息）；依本任務不錄 GIF。
    - 網路請求：API 請求共 16 個，全部成功（`POST /api/photos` 202、202、400；`GET /api/jobs/{job_id}` 7 次 200；`POST /api/photos/agent` 202；`POST /api/packages` 2 次；`GET /api/packages/{package_id}` 3 次），主機記為 `<api>`。兩個提交的 `job_id` 就是 Web 產生的 `Idempotency-Key`（任務服務以它當任務 ID），代表標頭有送到。瀏覽器工具看不到預檢請求，另以終端機送 `OPTIONS`（`Origin: http://localhost:4173`、要求 `POST` 與 `content-type,idempotency-key`）到 `/api/photos`、`/api/photos/agent`、`/api/packages`：三條都回 204，`access-control-allow-origin: http://localhost:4173`、`allow-methods: GET,POST`、`allow-headers: content-type,idempotency-key`。
    - console：只有瀏覽器擴充功能自己的訊息，Web 沒有任何錯誤或警告。
  - **照片函式**（`submission_forward` 共 3 行，`outcome` 都是 `ok`）：
    - 冷啟動的轉送 2,035 ms（`http_status` 202，任務服務也是冷啟動）；熱的轉送 289 ms（202）；帶 `action` 的請求 63 ms（400）。
    - REPORT：冷啟動 Init Duration 3,819.58 ms、轉送那次 Duration 2,037.91 ms、90 MB；熱的轉送 291.24 ms；帶 `action` 的轉送 65.82 ms。擷取 worker Duration 8,590.91 ms（23 張）、5,091.73 ms（34 張），Max Memory Used 681–691 MB。
    - `job_service_call`：`claim` ok 2 次（140–154 ms）、`save_extraction_log` ok 2 次（198–238 ms）、`complete` queued 2 次（60–89 ms）。
    - 錯誤日誌（`[ERROR]`、Traceback、`Task timed out`、`AccessDenied`、`Runtime.`）0 筆；結構化事件只有 `extraction_resources` 4 行，`extraction_skipped`、`extraction_rejected`、`extraction_log_not_saved`、`result_too_large`、`worker_event_ignored` 都是 0 筆。指標 Invocations 5、Errors 0、Throttles 0、AsyncEventsDropped 0。
  - **任務服務**：
    - 冷啟動處理 `POST /api/photos`（request `9d249d87`）：Init Duration 1,185.92 ms、Duration 304.15 ms，合計約 1.5 s，低於 02 設計的 5 s 門檻，不必調高逾時與派送的讀取逾時，這個 change 維持模板不改。之後另一個執行環境冷啟動一次（Init 541.15 ms）。
    - Duration：熱呼叫 1.52–229.56 ms（`POST /api/photos` 的熱提交含派送 229.56 ms），Max Memory Used 81–85 MB。
    - 錯誤日誌 0 筆；`job_result_ignored`、`job_result_failed`、`http_route_unknown`、`dispatch_failure` 都是 0 筆；`submit_rejected` 1 筆（`http_status` 400、`reason` `invalid_request`，就是帶 `action` 的那次）。指標 Invocations 24、Errors 0、Throttles 0、AsyncEventsDropped 0。
  - **任務文件**（以 `naver-readonly` 唯讀讀取）：
    - `8ab80d4c` 與 `6489ed55`：`parser` 是 `regular`、`blog_url` 是正規網址（桌面版主機）、`expires_at - created_at` 是 480、`dispatch_confirmed_at` 是 `null`（一般任務不確認派送）、有 `worker_claimed_at` 與 `worker_claim_token`、`completed`。
    - `ddd6fe07`：`parser` 是 `ai`、期限 480 秒、`dispatch_confirmed_at` 有值、`completed`、8 張。
  - **Go**：提交 Init 360.69 ms、Duration 335.33 ms、39 MB；worker Duration 4,001.14 ms、42 MB。`job_service_call`：`create` 185 ms、`confirm_dispatch` 104 ms、`claim` 112 ms 都是 ok，`complete` queued 27 ms。`model_call` 是 `success`，`job_summary` 的 `selection_source` 是 `model`、`model_selected_count` 8。沒有 ERROR、WARN、panic。
  - **打包服務**：Init Duration 709.23 ms、564.64 ms；23 張打包的 worker Duration 7,127.09 ms、350 MB；8 張的 900.08 ms、108 MB；`get_packageable` ok 4 次（82–194 ms，平均 132.25 ms）。錯誤日誌、`image_host_blocked`、`package_log_not_saved` 都是 0 筆。

  驗證結果：一般任務與 AI 任務都 `completed`、打包完成；一般任務的 `expires_at` 是 `created_at` 加 480；帶 `action` 的請求得到 400 與「這次送出的內容無法處理，請重新整理頁面後再試一次。」；照片函式的 `submission_forward` 沒有 `ok` 以外的 `outcome`；任務服務的 `job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆；任務服務冷啟動處理 `POST /api/photos` 約 1.5 s，沒有超過 5 s 門檻。

  **審查後補充（UTC 2026-12-18 13:01–13:21）**：PR #178 的 `/code-review high` 指出，轉送時 `json.dumps` 的預設值把每個中文、韓文字寫成 6 個位元組的 `\uXXXX`，很大的非 ASCII 本文轉送時會超過 Lambda 同步呼叫的 6 MB 上限。

  - **修正前（分支 `5eeffaa`）重現**：以 curl 送約 3.3 MB 的韓文本文（`{"blog_url": "가" × 1,100,000}`，跳脫後約 6.6 MB），回 HTTP 500。照片函式印 `submission_forward`（`outcome` 是 `invoke_error`，322 ms），錯誤是 `RequestEntityTooLargeException`（HTTP 413）。
  - **修正**（commit `817a591`）：`workers.invoke_sync` 改以 `_serialize_sync_payload` 序列化。非 ASCII 字元直接以 UTF-8 送出，不留多餘空白；含落單的代理字元時，退回全部跳脫。
  - **重新部署**：以 Deploy Test 部署 `817a591`（run 50302411344，三支函式 `Successful`），之後再暫停 Deploy Test。
  - **修正後**：
    - 同一個 3.3 MB 的請求回 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」（curl 6.2 s，含冷啟動）。`submission_forward` 是 `ok`、`http_status` 400、1,691 ms，照片函式 Init Duration 3,457.05 ms、Duration 1,746.87 ms、103 MB。
    - 帶 `action` 的請求回 400（74 ms）。
    - 一般提交（手機版網址）回 202（358 ms），任務 `completed`，14 張照片；擷取 worker 的 `claim` 147 ms、`save_extraction_log` 211 ms、`complete` 92 ms（queued）。
    - 任務服務只有兩筆 `submit_rejected`（兩個 400），沒有錯誤；照片函式沒有錯誤日誌。

- [x] 2.2 [after: 2.1] 依設計「合併前以 legacy_action_request 確認舊頁面已經走完」，在 PR 合併前以 `naver-readonly` 唯讀查正式環境照片函式的日誌群組：以 Logs Insights 查 `event = "legacy_action_request"`，以 UTC 日為單位計數並依 `action` 分組，範圍是 03 上線之後、日誌保留期內的每一天。

  沒過門檻就不合併，隔天再查；03 上線滿 14 天仍沒過就回報擁有者。

  驗證：
  - 03 已上線至少 3 天，而且最近連續 3 天每天都是 0 筆。
  - 每天的筆數與 `action` 分布寫在本任務下方，帳號 ID 遮蔽。

  **紀錄（2026-12-18 14:24 UTC，`naver-readonly`，正式環境照片函式的日誌群組）**：

  | UTC 日 | `legacy_action_request` | 照片函式的呼叫次數（`REPORT` 行） |
  | --- | --- | --- |
  | 12-17（03 於 19:19 上線之後） | 0（沒有任何 `action`） | 6 |
  | 12-18（到 14:24） | 0 | 0 |

  - 查詢：`filter event = "legacy_action_request" | stats count() by bin(1d), action` 與 `filter @type = "REPORT" | stats count() by bin(1d)`，範圍 2026-12-17 00:00 UTC 到查詢當下。
  - **擁有者決定提早判定通過**（2026-12-18）：上面的「連續 3 天」沒有走完，由擁有者改判。理由：03 上線後沒有任何帶 `action` 的請求；照片函式一天只有個位數呼叫，再等 3 天得到的多半是「沒人使用」，幾乎沒有新資訊；閒置的舊分頁本來就不送請求，等多久都偵測不到。合併的最壞情況是還開著舊分頁的人下一次操作看到「請重新整理頁面」，重新整理後正常，不會遺失資料。
- [x] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`，註明這是 API 的破壞性變更與回復下限），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **合併前**：比照 `infra/README.md` 的發版檢查清單，預覽 `prod-photo-resources` 的變更清單。
  - **部署**：Backend CD 建立 `backend-v3.0.0`；執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 在正式 Web 各送一篇一般任務與 AI 任務，都 `completed`。
    - 以 `curl` 送一次 `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000000"}` 到正式 `POST /api/photos`，得到 400 與重新整理的訊息。
    - 部署後到確認時：
      - 照片函式日誌群組的 `submission_forward` 沒有持續的失敗：以 `filter event = "submission_forward" | stats count(), avg(duration_ms), max(duration_ms) by outcome` 記錄各 `outcome` 的筆數與耗時。
      - `timeout` 與 `function_error`（任務服務可能已經建立任務，使用者手動重送會用新的 key，可能多一個任務）另以 `filter event = "submission_forward" and outcome in ["timeout", "function_error"] | stats count() by bin(1d)` 記錄每天的筆數，筆數不低時是提早做 change 05 的依據。
      - 任務服務的三個訊號沒有異常：`job_result_ignored`（`op = "complete"` 且 `expired` 或 `not_processing` 加 `status = "failed"`）、`job_result_failed`、`Throttles`／`Errors`／`AsyncEventsDropped`。

  驗證：
  - 變更清單只有三支函式的映像，沒有 `Replacement: True`。
  - 確認紀錄寫在本任務下方。

  **紀錄（2026-12-18，帳號 ID、API 主機與 ARN 遮蔽，預先簽名網址不記錄）**：

  - **合併前的變更清單**：沒有建立變更集，改以 `naver-readonly` 取出 `prod-photo-resources` 目前保存的模板與參數，和分支逐字比對。正式 stack 保存的模板把非 ASCII 字元存成 `?`，比對時把分支模板的非 ASCII 字元同樣換成 `?`，兩者完全相同；`PythonImageUri` 以外的參數也相同。模板裡引用 `PythonImageUri` 的只有三支函式（`PythonFunction`、`PackagerFunction`、`JobServiceFunction` 的 `ImageUri`），所以這次部署只會換三支函式的映像，沒有替換。
  - **合併**：PR #178 以 squash 合併為 `5e47424`（14:29 UTC 前後）。
  - **部署**：Backend CD run 50315812909：建置映像 14:29:57–14:31:37、部署正式環境 14:31:45–14:35:50（照片函式 `LastModified` 14:34:54），建立 `backend-v3.0.0` 與 GitHub Release。`gh workflow enable deploy-test.yml` 後，Deploy Test run 50315713779 部署 `main` 到測試環境，成功。
  - **舊頁面的請求**：以 `curl` 送 `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000000"}` 到正式 `POST /api/photos`（不帶 `Idempotency-Key`）：HTTP 400，本文 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`。
  - **正式 Web**（Claude in Chrome，`https://leoho0722.github.io/naver-blog-image-downloader/app`，Web 1.9.0）：
    1. 一般任務，網址 `https://m.blog.naver.com/edament/224238392216`：`POST /api/photos` 202，588 ms；輪詢 4 次（93–115 ms）後 `completed`，23 張。
    2. AI 任務，網址 `https://m.blog.naver.com/danharutravel/224192039897`：`POST /api/photos/agent` 202，794 ms；輪詢 2 次（96–107 ms）後 `completed`，8 張。
    - console 沒有錯誤。
  - **部署後到確認時（14:34:54–14:39 UTC）**：
    - 照片函式的 `submission_forward` 共 2 行，`outcome` 都是 `ok`：`http_status` 202 一行 345 ms（一般任務）、400 一行 2,272 ms（舊頁面的請求，任務服務冷啟動）。`timeout` 與 `function_error` 0 筆。
    - 照片函式的擷取 worker：`claim` ok 149 ms、`save_extraction_log` ok 123 ms、`complete` queued 70 ms；沒有 `extraction_skipped`、`extraction_rejected`、`extraction_log_not_saved`、`worker_event_ignored`、`result_too_large`，也沒有錯誤、逾時或 `AccessDenied`。照片函式 `REPORT` 3 行：Init 最長 3,883 ms、Duration 最長 9,569 ms、記憶體最多 679 MB。
    - 任務服務：被丟掉的付費結果（`job_result_ignored`，`op = "complete"` 且 `expired` 或 `not_processing` 加 `status = "failed"`）0 筆、`job_result_failed` 0 筆、沒有錯誤；`REPORT` 15 行，Init 最長 1,746 ms、Duration 最長 292 ms。
    - Lambda 指標（14:30 起，指標可能延遲數分鐘）：任務服務 `Throttles`、`Errors`、`AsyncEventsDropped` 都是 0；照片函式 `Errors`、`Throttles` 都是 0。

## 3. 進度記錄

- [x] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 04 已完成：
  - action 已拿掉、提交由任務服務決定、一般任務期限 8 分鐘。
  - 2.2 的門檻數字。
  - `submission_forward` 的耗時，以及 `timeout`、`function_error` 每天的筆數。
  - 05 要注意的事：平台 patch 只換 `POST /api/photos` 的整合對象與呼叫權限，行為不變；06 才收回照片函式的權限。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。

  **紀錄**：2026-12-18 在 #69 留言（issuecomment-7843704128），並更新 #69 本文：勾選「一般任務沿用 #70 已上線的寫入操作」「任務服務規定建立任務必須帶 Idempotency-Key」「所有任務套用 8 分鐘期限」三項，「`POST /api/photos` 改接任務服務」與「`packager.client` …一併移除」兩項註明 04 已完成的部分。
