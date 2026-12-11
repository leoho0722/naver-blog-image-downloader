## Context

- `apps/backend/src/helper.py` 有一份模組層級的清單 `_logs`（以下稱 log list）。`debug_print`、`log_entry`、`log_event` 不論 `DEBUG_MODE` 都會把紀錄加進去；`get_logs()` 回傳副本，`clear_logs()` 清空。
- 讀取 log list 的只有兩個 worker：擷取 worker（`extraction/naver.py`）開始時清空，結束時經 `jobs.service.save_extraction_log` 寫進 `jobs/{job_id}/{job_id}_logs.json`；打包 worker（`packager/worker.py`）開始時清空，結束時經 `repository.save_package_log` 寫進 `jobs/{package_id}/{package_id}_logs.json`。
- 兩個 Lambda 入口共用同一個映像：照片函式 `app.lambda_handler`、打包服務函式 `packager_app.lambda_handler`。Lambda 會重複使用執行環境，同一個執行環境一次只處理一個呼叫，模組層級的 log list 會跨呼叫保留。
- 實測（見 proposal）：照片函式每個 `status` 請求加入 4 筆、約 5 KiB，連續 20,000 個請求後 log list 佔 97.5 MiB；打包服務的內部請求最多加一筆短訊息。
- 先前的決定：
  - `log-ignored-worker-events` / 「以 helper.log_event 印出 worker_event_ignored 紀錄」：讓 `log_event` 同時收進 log list，並把 log list 跨呼叫累積當成既有行為接受，理由是「執行環境回收時就清掉」。這個 change 不推翻它：`log_event` 照舊收進 log list，只是 log list 改成每次呼叫開始時清空。
  - `log-ignored-worker-events` 的不做範圍：「不改 `debug_print`、`log_entry` 與寫進 S3 的 log 檔格式」。這個 change 同樣不改。

## Goals / Non-Goals

**Goals:**

- log list 的大小只和單次呼叫有關：兩支函式連續處理多少個呼叫，都不會留下前面呼叫的紀錄。
- 兩個 worker 寫進 S3 的 log 檔內容與修改前相同。
- `debug_print`、`log_entry`、`log_event` 印到標準輸出的內容與修改前相同。

**Non-Goals:**

- 不改三個 helper 的收集與印出方式，也不改 log 檔的格式與位置。
- 不減少單次呼叫記下的內容（例如不再記完整事件）；單次呼叫的量不是這次的問題。
- 不改 `DEBUG_MODE` 的意義。
- 不處理 #116（`extract_route_info` 遇到非 API Gateway 格式的事件會拋錯）。
- 不在正式環境量測記憶體或執行環境存活時間；修正不依賴這些數字。
- 不改 Go 後端（`apps/backend-go/`）。

## Decisions

### 兩個 Lambda 入口在每次呼叫開始時清空 log list

`app.lambda_handler` 與 `packager_app.lambda_handler` 的第一個動作是 `helper.clear_logs()`，在記下任何紀錄（例如照片函式的 `Event:`）之前執行，所有事件都適用：API 請求、CORS preflight、找不到路由、請求內容格式錯誤、背景 worker 事件、打包服務的內部請求。

- 理由：根本原因是 log list 沒有「一次呼叫」的邊界。入口是每次呼叫都會經過、而且只有兩個的地方，在這裡清空就涵蓋所有路徑，不必逐一檢查各個 handler。
- 替代方案：
  - API 路徑不收進 log list、只在 `DEBUG_MODE` 時印出：不採用。`debug_print` 要知道目前是 API 請求還是 worker，`routes/photos.py`、`packager/service.py` 這些共用程式都會受影響，效果和入口清空相同，改動卻大得多。
  - 只記長度等摘要、不記完整事件：不採用。每筆變小，但 log list 仍然沒有上限，不是根本修正。
  - 呼叫結束時（`finally`）清空：不採用。效果相同，但要處理 handler 拋錯的路徑，入口開頭清空更簡單；代價是最後一次呼叫的紀錄會留到下一次呼叫開始，量只有一次呼叫。
  - 給 log list 設筆數上限（例如 `collections.deque(maxlen=...)`）：不採用。擷取 worker 會逐張記下圖片網址，上限會截掉 worker 自己的 log；上限要設多少也沒有依據。
  - 在 `routes/photos.py` 或 `router` 清空：不採用。找不到路由、格式錯誤的請求、背景 worker 事件都不會經過那裡。

### worker 開始時的清空保留

兩個 worker 開始時照舊呼叫 `helper.clear_logs()`。

- 理由：log 檔的意思是「這次 worker 執行的紀錄」，由 worker 自己保證，不依賴是誰呼叫它。照片函式入口清空後記下的 `Event:`，仍由擷取 worker 開始時清掉，所以 log 檔內容和現在一樣。
- 替代方案：移除 worker 的清空、只靠入口清空。不採用：入口的 `Event:` 會跑進 log 檔，改變 log 檔內容，違反本 change 的目標。

### 測試以同一個行程模擬執行環境被重複使用

新測試在同一個測試行程裡，對同一個入口連續送多個呼叫，用來代表同一個執行環境被重複使用。「只剩最後一次呼叫的紀錄」以兩點判斷：沒有任何紀錄提到前面呼叫用到的識別碼，以及筆數和只送最後那個呼叫時相同。

- 理由：不寫死每個請求記幾筆，路由日後多記或少記一筆，測試也不需要改。
- 限制：測試裡照片函式與打包服務在同一個行程。照片函式轉送 `package`、`package_status` 時，打包服務入口會清掉照片函式這次請求先前的紀錄；正式環境是兩支不同的函式，不會發生。所以照片函式的「只剩最後一次呼叫」測試不使用 `package`、`package_status` 請求。

## Implementation Contract

**Behavior（行為）**

- 照片函式與打包服務函式每次呼叫結束時（不論正常回傳或拋錯），`helper.get_logs()` 只含這次呼叫記下的紀錄。
- 對外回應、S3 讀寫、Lambda 呼叫、標準輸出都和修改前相同。
- 擷取 worker 與打包 worker 寫進 S3 的 log 檔不含前面呼叫的紀錄（修改前就成立，這次加測試看守）。

**Interface（介面）**

- `app.lambda_handler(event, context)` 與 `packager_app.lambda_handler(event, context)` 的簽名與回傳值不變，第一個動作改成 `helper.clear_logs()`。
- `helper.py` 的函式簽名不變；`clear_logs` 與 log list 的說明改成「每次 Lambda 呼叫開始時由入口清空，worker 開始時也會清空」。

**Tests（測試）**：新檔 `apps/backend/tests/test_invocation_log_scope.py`，用 `tests/flow_wiring.py` 的 `install_backend_fakes`；每個測試開始時呼叫 `helper.clear_logs()`，並以 `addCleanup` 在結束時再清一次，避免影響其他測試。

- `backend-api-routes / Do not carry entries across invocations`：範例表四種前面的呼叫各一個 subTest；斷言沒有紀錄提到 job A 的 `job_id`，而且筆數等於只送 job B 的 `status` 時的筆數。修改入口前執行這個測試必須失敗，失敗輸出要記進 tasks.md。
- `backend-api-routes / Store only the worker's own entries in the extraction log`：以 `download` 建立 job A（worker 先不執行），送三個 job B 的 `status`，再以 `run_dispatched_workers` 執行 job A 的擷取 worker；讀 `jobs/{A}/{A}_logs.json` 斷言。修改前就會通過，屬於回歸看守，要在 tasks.md 註明。
- `backend-image-packaging / Do not carry entries across invocations`：範例表兩種前面的呼叫各一個 subTest，最後的呼叫是 `get_package` 查 `unknown-package`；以打包服務入口（`packager_app.lambda_handler`、`flow_wiring.packager_context()`）直接呼叫。修改前必須失敗。
- `backend-image-packaging / Store only the worker's own entries in the package log`：修改前就會通過，屬於回歸看守。
- 每個測試上方加 `# spectra-scenario: <capability> / <scenario>` 註記；有範例表的再加 `/ earlier invocations`。

**Docs（文件）**：`apps/backend/CLAUDE.md`

- 路由層的 `app.py`、`packager_app.py` 兩行，以及 `helper.py` 那一行，補上「每次呼叫開始時清空 log list」。
- 「路由分派流程」在第 1 步之前補上「清空 log list」。
- 三份 README 的 `helper.py` 只寫「log 收集」，不需要改。

**Version（版號）**：後端 patch，2.1.4 → 2.1.5；在 `apps/backend` 執行 `uv version --bump patch`，`pyproject.toml` 與 `uv.lock` 一起更新。

**Scope（範圍）**

- 範圍內：兩個入口加上清空、`helper.py` 的說明、新測試檔、`apps/backend/CLAUDE.md`、版號。
- 範圍外：`helper.py` 三個收集函式的行為、`routes/`、`packager/` 的其他程式、`workers.py`、`infra/`、`apps/web/`、`apps/backend-go/`。

**Acceptance（驗收）**

- devcontainer 內後端完整 `unittest`、`ruff check .`、`ruff format --check .` 全部通過。
- `spectra coverage clear-debug-logs-per-invocation` 顯示 4 個情境都有測試註記。
- 部署後：Backend CD 成功、`backend-v2.1.5` release 存在，正式 API 的兩個對照請求照常回應（`{"action": "download"}` 回 HTTP 400「缺少 blog_url 參數」、`{"action": "zip"}` 回 HTTP 400「未知的 action: zip」）。不用 `status` 當對照：查不存在的任務時，正式角色沒有 `s3:ListBucket`，S3 回 `AccessDenied`，依 spec 本來就回 500（`reject-malformed-request-body` 於 2026-12-11 實測）；查真的任務又要先在正式環境建立任務。log list 只在記憶體裡，正式環境無法從外部觀察，所以清空的行為以測試為準。

## Risks / Trade-offs

- [最後一次呼叫的紀錄會留到下一次呼叫開始] → 量只有一次呼叫；`status` 實測約 5 KiB。
- [worker 的單次呼叫仍可能記下很多筆] → 這是 log 檔本來的內容，結束時寫進 S3，下一次呼叫開始就清掉。
- [日後新增第三個 Lambda 入口時忘了清空] → `apps/backend/CLAUDE.md` 註明每個入口要在開頭清空；新測試涵蓋目前的兩個入口（`flow_wiring.Entry` 的兩個值）。
- [測試裡兩個入口在同一個行程，照片函式轉送打包服務時會互相清掉紀錄] → 正式環境不會發生；測試設計避開這種請求（見 Decisions）。

## Migration Plan

- 合併後由 Backend CD 建置映像並部署兩支函式；不需要搬移資料，也不改基礎設施。
- 回復方式：revert 這個 commit，再由 Backend CD 部署上一版；或在 Lambda 改回上一版映像。

## Open Questions

無。
