## Problem

照片函式（`app.lambda_handler`）與打包服務函式（`packager_app.lambda_handler`）會把處理過程的紀錄收進一份模組層級的清單（`helper._logs`，以 `helper.get_logs()` 讀取）。這份清單只有在兩個背景 worker 開始時才會清空，所以同一個 Lambda 執行環境如果連續只處理 API 請求、中間沒有執行 worker，清單就只增不減（#115）。清單只有兩個 worker 會讀，用途是結束時寫進 S3 的 log 檔；API 請求加進去的紀錄從來沒有被讀過，只是佔記憶體。

**實測**（2026-12-11，devcontainer、Python 3.12，以 `apps/backend/tests/flow_wiring.py` 的替身取代 S3 與 Lambda，不連 AWS）。`status` 請求的事件補上正式 API Gateway v2 常見的 headers 與 requestContext 欄位，轉成文字約 1,640 字元：

| 量測項目 | 結果（實測） |
| --- | --- |
| 照片函式每個 `status` 請求加入的紀錄 | 4 筆：`Event:`（1,647 字元，`app.lambda_handler`）、`Raw Event:`（1,651，`_read_request_body`）、`Parsed Request Body:`（91）、`Response:`（297，`routes/photos.py`） |
| 照片函式連續處理 20,000 個 `status` 請求 | 清單增加 80,000 筆；清單本身（每筆的 dict、字串、時間戳）佔 97.5 MiB，平均每個請求 4.99 KiB；行程最高常駐記憶體 47 → 195 MiB |
| 打包服務 `get_package`、對未完成任務的 `request_package` 各一次 | 清單增加 0 筆；只有快取命中或建立打包任務時會加一筆短訊息 |

**影響推算**（估計，未實測）：兩支正式函式的記憶體都是 2048 MB（`infra/photo-resources.yaml`）。以每個請求約 5 KiB 計算，同一個執行環境要連續處理約 30 萬個 API 請求、中間都沒有執行 worker，清單才會佔到約 1.5 GiB。Web 每 3 秒輪詢一次狀態（`apps/web` 的 `POLL_INTERVAL`），一位使用者約每小時 1,200 個請求。執行環境能存活多久沒有量測；能確認或推翻這個推算的是正式環境 CloudWatch 的「Max Memory Used」與執行環境存活時間。照目前的流量，用完記憶體的機率低，但清單沒有上限。這個 change 的決定不依賴這個推算：不論機率高低，修正都很小，也不改變任何對外行為。

重現方式：在測試替身下對 `app.lambda_handler` 連續送 `status` 請求，`helper.get_logs()` 的筆數會隨請求數等比例增加。

## Root Cause

清單的清空時機只綁在 worker：`helper.clear_logs()` 只有擷取 worker（`apps/backend/src/extraction/naver.py`）與打包 worker（`apps/backend/src/packager/worker.py`）在開始時呼叫。兩個 Lambda 入口沒有在每次呼叫時清空，而 `debug_print`、`log_entry`、`log_event` 不論 `DEBUG_MODE` 都會把紀錄收進清單。Lambda 會重複使用同一個執行環境，模組層級的清單會跨呼叫保留，所以不是 worker 的呼叫留下的紀錄一直留在清單裡。

`log-ignored-worker-events` 的決策「以 helper.log_event 印出 worker_event_ignored 紀錄」當時把這個累積當成既有行為接受，理由是「執行環境回收時就清掉」。#115 的實測確認清單在執行環境存活期間沒有上限。

## Proposed Solution

把清單的保存範圍改成「一次 Lambda 呼叫」：兩個入口在處理任何事件之前，先呼叫 `helper.clear_logs()`。

- 清單最多只保留目前這次呼叫的紀錄，連續處理多少個請求都不會累積。這直接移除根本原因：每次呼叫都從空清單開始，清單的大小只和單次呼叫有關。
- worker 寫進 S3 的 log 內容不變。worker 開始時本來就會清空，入口清空後記下的 `Event:` 也會在 worker 開始時清掉，和現在一樣。
- 兩個 worker 開始時的 `clear_logs()` 保留。
- `debug_print`、`log_entry`、`log_event` 的收集與印出方式不變，log 檔格式也不變，延續 `log-ignored-worker-events` 的不做範圍。

## Non-Goals (optional)

不做的範圍與不採用的替代方案寫在 design.md。

## Success Criteria

- `apps/backend/tests/test_invocation_log_scope.py` 的新測試通過：
  - 照片函式連續處理多個呼叫後，`helper.get_logs()` 只剩最後一次呼叫的紀錄，筆數和只處理那一次時相同。前面的呼叫包括 API 請求、格式錯誤的請求內容、找不到路由的請求、被忽略的 worker 事件。
  - 打包服務函式連續處理多個呼叫後，`helper.get_logs()` 不含前面呼叫的紀錄。
  - 先處理其他呼叫、再執行擷取 worker 或打包 worker 時，寫進 S3 的 log 檔不含前面呼叫的紀錄。
- 修改入口之前，上述「只剩最後一次呼叫的紀錄」的測試會失敗，證明測試確實抓得到累積。
- 在 devcontainer 跑後端完整 `unittest`，以及 `ruff check`、`ruff format --check`，全部通過。
- 部署後 Backend CD 成功、`backend-v2.1.5` release 存在，正式 API 的對照請求照常回應：`{"action": "download"}` 回 HTTP 400「缺少 blog_url 參數」，`{"action": "zip"}` 回 HTTP 400「未知的 action: zip」。

## Impact

- Affected specs: backend-api-routes, backend-image-packaging
- Affected code:
  - Modified:
    - apps/backend/src/app.py
    - apps/backend/src/packager_app.py
    - apps/backend/src/helper.py
    - apps/backend/CLAUDE.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
  - New:
    - apps/backend/tests/test_invocation_log_scope.py
  - Removed: 無
