## Context

路由切換 C（#69）分成六個依序上線的 change，這是第四個。前三個已經備好：

- 01：三邊共用的文章網址檢查 `normalize_blog_url`。
- 02：任務服務接受 `POST /api/photos` 的 API Gateway 事件，提交時以 `parser: "regular"` 建立任務（期限 480 秒）並派送擷取 worker。
- 03：擷取 worker 只經任務服務讀寫任務；照片函式拿到 `JOB_SERVICE_FUNCTION_NAME` 與呼叫任務服務的權限。

**現況**（`apps/backend/src/routes/photos.py` 的 `handle_photos`，2026-12-17 盤點）：`POST /api/photos` 依本文的 `action` 分派。

| `action` | 照片函式做的事 |
| --- | --- |
| 沒有、`download` | 以 `normalize_blog_url`（01 起的名稱）檢查網址，以舊的 `jobs.service.create` 建立任務（期限 300 秒），以 `invoke_async` 派送事件 |
| `status` | `routes.job_responses.job_status_response`，直接讀 `jobs/` |
| `package`、`package_status` | `packager.client` 同步轉給打包服務 |

請求內容檢查（`request_body.read_request_body`）在 `app.py` 查到路由之後、分派之前執行。

**Web**：

- Web 1.9.0（`web-v1.9.0`）起提交只送 `{"blog_url"}` 加 `Idempotency-Key`，狀態與打包改走 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`。
- `web-v1.8.2` 以前的頁面仍送 `action`，並且每 3 秒輪詢一次 `status`。這是 `apps/web/src/lib/hooks/use-polling.ts` 在那個 tag 的預設值。

## Goals / Non-Goals

**Goals:**

- `POST /api/photos` 的提交與拒絕只由任務服務決定，一般任務改成 8 分鐘期限。
- 拿掉四個 action（破壞性變更），舊頁面看到「請重新整理頁面」的訊息。
- spec 不再以 action 描述任何行為。
- 照片函式入口不再載入任務規則、打包程式與請求內容檢查。
- 合併前以正式環境的資料確認舊頁面已經走完。

**Non-Goals:**

- **API Gateway 改接任務服務**：`05-point-photo-route-at-job-service`。
- **刪除轉送與路由程式、收回照片函式的 S3 權限與其他環境變數、權限與匯出**：`06-retire-photo-function-routes`。
- **#116**：`extract_route_info` 遇到非 API Gateway 事件可能拋錯。這一步不改它，06 隨路由程式一起處理。
- **#125**：記憶體用完的根本解法。

## Decisions

### 照片函式把 POST /api/photos 原樣轉給任務服務

照片函式收到 `POST /api/photos` 時，不讀本文與標頭，把整個 API Gateway 事件當成 payload，同步呼叫任務服務，回傳任務服務的回應物件。

**理由**：

- **規則只有一份**：02 的任務服務路由已經實作完整的提交規則（本文、網址、`Idempotency-Key`、建立、派送、所有回應碼與紀錄），照片函式不必留第二份。
- **05 只換整合對象**：任務服務收到的事件和 05 之後 API Gateway 直接送來的完全相同，所以 05 只換整合對象，行為不變。
- **版號規劃**：#69 規劃 Python major、平台 patch。破壞性變更（拿掉 action）由這個 Python major 上線，平台 patch 不帶任何行為變更，回復時也各自獨立。

**替代方案**：

- **讓平台先把路由改接任務服務（05 先做）**：拿掉 action 的時間點會落在平台 patch 上，與版號規劃不符。照片函式的舊程式也會在路由切走之後還保留一段時間沒人用。不採用。
- **照片函式自己檢查本文再轉送**：重複 02 的規則，兩份會分歧。不採用。

### 轉送以同步呼叫進行，只有節流回 503

**呼叫方式**：`workers.invoke_sync(function_name, event, read_timeout_seconds=15)`，關閉 SDK 重試，只呼叫一次。

- 15 秒的依據：任務服務自己逾時 10 秒，再留 5 秒給冷啟動，與 `jobs.client` 呼叫任務服務的讀取逾時相同。
- 15 秒短於 API Gateway 的 30 秒整合逾時。

**結果的處理**：`outcome` 直接用 02 的呼叫失敗分類（`workers.ServiceCallFailure.kind`），與 Python、Go 的 `job_service_call` 同一組值。

| 呼叫結果 | 照片函式的回應 | `submission_forward` 的 `outcome` |
| --- | --- | --- |
| JSON 物件，`statusCode` 是整數（不是布林） | 原樣回傳 | `ok`，另帶 `http_status` |
| Lambda 因並行名額不足拒絕（`ServiceThrottledError`） | 503「服務暫時忙碌，請稍後再試一次。」 | `throttled` |
| 任務服務回報函式錯誤 | 以函式錯誤結束（API Gateway 回 500） | `function_error` |
| payload 不是 JSON 物件 | 以函式錯誤結束 | `not_json_object` |
| JSON 物件但沒有整數 `statusCode` | 以函式錯誤結束 | `malformed_response` |
| 連線或讀取逾時 | 以函式錯誤結束 | `timeout` |
| 連不上 Lambda 服務 | 以函式錯誤結束 | `connection_error` |
| 其他 AWS 錯誤 | 以函式錯誤結束 | `invoke_error` |
| `JOB_SERVICE_FUNCTION_NAME` 沒設定或是空字串，沒有呼叫 | 以函式錯誤結束 | `not_configured` |

**為什麼只有節流回 503**：

- 節流時任務服務沒有執行，Web 以同一把 `Idempotency-Key` 重送是安全的，訊息和任務服務自己忙碌時相同。
- 其他失敗時，任務服務可能已經建立任務，照片函式無法判斷，維持函式錯誤，和目前照片函式遇到未預期錯誤的行為一樣。
- 重送同一把 key 會得到 `create` 的重送結果，不會重複建立。但 Web 只對網路錯誤、逾時與 502、503、504 以同一把 key 自動重送，500 不重送；使用者手動再送會產生新的 key。
- 不回 502 或 504 讓 Web 以同一把 key 自動重送，理由有三：函式錯誤會進 Lambda 的 `Errors` 指標與錯誤監控，改回 HTTP 回應就成了成功的呼叫，任務服務出問題時只剩 `submission_forward` 紀錄看得到；Web 對 502、503、504 最多送 3 次，`timeout` 每次要等 15 秒，使用者要等更久才看到錯誤，任務服務執行失敗（`function_error`）時，自動重送也只會讓出問題的服務多收兩次請求，並佔用和輪詢、擷取 worker 共用的並行名額（帳戶上限 10）；這一段轉送在 change 05 就消失，改回應碼要改 spec、測試並重做演練，只為了一段很快會移除的路徑。代價是使用者看到 500 後手動重送會用新的 key，可能多一個任務、多擷取一次，由 `submission_forward` 的 `timeout`、`function_error` 每天筆數量測，筆數不低時提早做 change 05。

**`submission_forward` 紀錄**：

- 每次轉送印一行，供演練與正式確認量測多一段呼叫的耗時。
- 不放事件、本文、標頭、網址與函式名稱。
- 05 之後這一段消失，紀錄也跟著消失，所以不沿用 `job_service_call` 的名稱，避免以 `op` 分組的查詢多出一個不是任務服務操作的值。

### 舊頁面的拒絕訊息由任務服務回答

`web-v1.8.2` 以前的頁面送的本文帶 `action`，也沒有 `Idempotency-Key`。02 的任務服務路由規定本文只能有 `blog_url`，否則回 400「這次送出的內容無法處理，請重新整理頁面後再試一次。」。

- 舊頁面把 4xx 的 `error` 原樣顯示，使用者看到的就是 #68 交接要求的「請重新整理頁面」。
- 照片函式不另外判斷 `action`，也不保留「未知的 action」的回應。
- `photo-jobs` 新增「Both kinds of photo jobs use the same routes and deadline」，把「沒有任何路由以 `action` 選擇操作」寫成共用規則。

### 合併前以 legacy_action_request 確認舊頁面已經走完

這是 #68 交接的上線訊號：舊頁面已經沒有在使用 `POST /api/photos` 的 action。

**量測方式**：以 `naver-readonly` 唯讀查正式環境照片函式的日誌群組，在 PR 合併前執行。

- 以 CloudWatch Logs Insights 查 `event = "legacy_action_request"`，以 UTC 日為單位計數，並依 `action` 分組。這筆紀錄由 03 加上（03 的決策「照片函式記錄帶 action 的請求，作為 04 合併門檻的訊號」）。
- Web 1.9.0 起的提交不帶 `action`，所以帶 `action` 的請求只會來自 1.8.2 以前的舊頁面。

**門檻**：最近連續 3 天每天都是 0 筆。

- **前提**：03 已在正式環境上線至少 3 天；查詢範圍不超過日誌保留期（正式環境 7 天，`infra/photo-resources.yaml` 的 `LogRetentionInDays`）。
- **為什麼是 3 天**：估計值。舊頁面是沒有重新整理的分頁，使用者回來時多半會重新載入；連續 3 天沒有任何請求，代表已經沒有人停在舊頁面。這個天數無法事先量測，以正式環境每天筆數的變化確認：筆數隨天數遞減到 0，3 天就足夠。
- **比比例門檻直接**：不必估計舊頁面每篇送幾次 `status`，也不必對照 API Gateway 的請求數與一般任務數。

**沒過門檻時**：不合併，隔天再查。03 上線滿 14 天仍沒過，就回報擁有者決定，例如在 Web 加提示，或接受舊頁面看到重新整理的訊息。

每天的筆數與 `action` 分布寫在 tasks.md 對應任務下方，帳號 ID 遮蔽。

### spec 以改名保留需求，只移除照片函式轉送打包的那一條

以 action 描述的需求，內容其實是打包或查詢的規則，只是入口寫成 action。所以改名並改寫成路由，情境與範例表盡量保留：

| 原需求 | 改成 |
| --- | --- |
| Package action accepts job_id and optional indices | Package requests accept job_id and optional indices（`POST /api/packages`） |
| Package status query returns current state | Package status route returns current state（`GET /api/packages/{package_id}`） |
| Status query reports the stored regular job | The job status route reports the stored regular job（`GET /api/jobs/{job_id}`） |
| Python accepts regular extraction jobs asynchronously | The photo function forwards regular job submissions to the job service |
| The photo function rejects malformed request bodies | API routes reject malformed request bodies（任務服務與打包服務共用） |

**其他改寫**：

- 「The packaging service answers the package routes」與「The job service answers the job status route」原本寫成「和照片函式的 action 回應相同」，改成直接引用上表的需求。
- 「The job service answers internal requests」的 `get` 改以任務狀態路由的規則為準。

**只有一條整條移除**：「Photo function forwards package actions to the packaging service」，它描述的轉送本身已經不存在。

**請求內容檢查的一處放寬**：舊需求要求「處理被拒絕的請求時不建立任何 AWS 用戶端」。改成共用規則時只保留「不呼叫 S3、不呼叫 Lambda」：任務服務與打包服務的用戶端由各自的模組管理，建立時機不屬於這條規則。

### 移除照片函式不再使用的程式，保留路由骨架給 06

**移除**：

- `routes/photos.py`：四個 action 的處理改寫成轉送；`_handle_submit`、`_handle_status`、`_handle_package`、`_handle_package_status` 刪除。
- `data_models.PhotoAction`。
- `jobs.service.create`。`REGULAR_JOB_LIFETIME_SECONDS` 保留：舊任務沒有整數 `expires_at` 時，`regular_job_deadline` 仍以 `created_at` 加這個值推算。
- `packager/client.py`，以及它專用的測試 `tests/test_package_forwarding.py`。
- `app.py` 的請求內容檢查：照片函式只剩轉送，不讀本文。

**保留**：

- `router.route`、`find_handler`、`extract_route_info` 與 `app.py` 的路由查找。06 刪除轉送時一起處理，並修 #116。
- `routes.job_responses`：任務服務的 `GET /api/jobs/{job_id}` 使用。
- `blog_url.normalize_blog_url` 與 `BLOG_URL_REJECTED_MESSAGE`：擷取 worker 檢查認領回來的網址時仍在使用（03）。

**邊界測試**：`tests/test_architecture_boundaries.py` 新增「照片函式入口的匯入鏈不含 `jobs.service`、`jobs.repository`、`packager` 底下任何模組與 `request_body`」，違反時列出模組。

### 版號、回復下限與文件

**版號**：Python major（2.5.0 → 3.0.0）。API 的破壞性變更：`POST /api/photos` 不再接受 `action`。

**`infra/README.md` 的回復下限**：

- **Web**：不能回到 `web-v1.9.0` 之前。之前的版本送 `action`，只會看到重新整理的訊息。
- **Python**：
  - revert 這個 PR 並 bump patch，action 會回來，回復本身安全。
  - 任務服務建立的一般任務（`parser: "regular"`、480 秒）舊的 `status` 仍讀得到。
  - 05 部署之後，API Gateway 已直接接任務服務，回復 Python 不會讓 action 回來。

**文件**：

- `apps/backend/CLAUDE.md`：照片函式的職責、轉送、`submission_forward`、已移除的模組。
- `apps/backend/README.md`：API 一節不再列 action，改列五條路由。
- `apps/backend/tests/api.http`：改成五條路由的範例。

### 演練、合併門檻與上線

**測試環境演練**：

- 以 Deploy Test 部署分支，用 Claude in Chrome 從本機 Web 開發伺服器走完整流程：
  - 一般任務與 AI 任務。
  - 相簿、全部下載（ZIP 只存到 scratchpad）。
  - 一篇不存在的文章。
- 另在同一個分頁以 `fetch` 送 `{"action": "status", "job_id": ...}` 到測試 API，確認畫面會顯示的訊息是重新整理的那一句。
- **記錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），加記：
  - `submission_forward` 的 `duration_ms`，冷熱各一次。
  - 任務服務因此多出的冷啟動。

**合併前**：

- 門檻查詢（見決策「合併前以 legacy_action_request 確認舊頁面已經走完」）。
- 預覽正式環境的變更清單：應只有三支函式的映像，模板沒有改動。

**合併後**：在正式 Web 各送一篇一般任務與 AI 任務，並以 `curl` 送一次帶 `action` 的請求，確認 400 與訊息。

## Implementation Contract

**可觀察的行為**

- `POST /api/photos` 的回應由任務服務決定，見 spec「The photo function forwards regular job submissions to the job service」：
  - 新建的一般任務 `parser: "regular"`、`expires_at = created_at + 480`。
  - 帶 `action` 的本文回 400 重新整理的訊息。
- 狀態查詢與打包只經 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`，回應碼與內容和改寫前的 spec 相同。

**介面與資料形狀**

- 新紀錄事件 `submission_forward`：`outcome`、`duration_ms`，選用 `http_status`。
- 移除：`data_models.PhotoAction`、`jobs.service.create`、`packager.client`。
- 模板與環境變數不變。

**失敗模式**

- 任務服務被節流：503。
- 其他轉送失敗：以函式錯誤結束。
- 舊頁面：400 重新整理的訊息。

**驗收**

- 在 devcontainer 執行 `ruff check`、`ruff format --check`、`python -m unittest`，全部通過，含新的轉送測試與邊界測試。
- 演練、門檻查詢與正式確認的紀錄寫在 tasks.md 對應任務下方。

**範圍**

- **在範圍內**：照片函式的入口與路由、移除的模組、受影響的測試、文件、版號。
- **不在範圍內**：任務服務與打包服務的規則（02 與既有程式）、模板與平台、Go、Web。

## Risks / Trade-offs

- [每次提交多一段照片函式到任務服務的同步呼叫，兩支函式同時佔用帳戶的並行名額（上限 10）] → 演練量測 `submission_forward` 的 `duration_ms` 與任務服務的冷啟動；05 之後這一段消失。被節流時回 503，Web 以同一把 key 重送是安全的。
- [部署當下還開著的舊頁面，下一次輪詢就看到重新整理的訊息] → 合併前的門檻確認舊頁面已經很少；訊息明確請使用者重新整理，重新整理後是 1.9.0 以後的頁面。
- [照片函式以函式錯誤結束時，API Gateway 回 500 的通用內容] → 與目前照片函式遇到未預期錯誤的行為相同；`submission_forward` 會留下呼叫失敗的分類（例如 `function_error`、`timeout`）。
- [轉送時事件重新序列化，非 ASCII 字元可能變長，超過 Lambda 同步呼叫 6 MB 的上限] → 已修正。原本 `json.dumps` 的預設值把每個中文、韓文字寫成 6 個位元組的 `\uXXXX`。PR #178 的 `/code-review high` 指出這點，測試環境以約 3.3 MB 的韓文本文重現：Lambda 回 `RequestEntityTooLargeException`，API Gateway 回 500。`workers.invoke_sync` 改以 `_serialize_sync_payload` 序列化：非 ASCII 字元直接以 UTF-8 送出，不留多餘空白；含落單的代理字元時退回全部跳脫。轉送的內容因此和收到的事件差不多大，同一個請求改由任務服務回 400（紀錄見任務 2.1 的「審查後補充」）。剩下的風險只在收到的事件本身就接近 6 MB 時：轉送仍可能超過上限而回 500。只有刻意送數 MB 本文的請求才會發生（任務服務本來就只收 16384 位元組），不影響正常使用。
- [門檻的 3 天是估計] → 以正式環境每天筆數的變化確認；03 上線滿 14 天仍沒過就回報擁有者，量測方法見決策「合併前以 legacy_action_request 確認舊頁面已經走完」。

## Migration Plan

1. 實作與驗證：任務 1.1–1.6。1.1–1.3 先把測試改走路由（目前的程式就能通過），1.4 才換成轉送，1.5 再刪除不用的程式。
2. 測試環境演練：任務 2.1。
3. 門檻查詢：任務 2.2，沒過不合併。
4. 開 PR、審查、合併：任務 2.3。Backend CD 部署 `backend-v3.0.0`，之後做正式確認。
5. 之後依序：05（平台 patch，API Gateway 改接任務服務）、06（Python patch，刪除轉送並收回權限）。
6. **回復**：revert 這個 PR 並 bump patch，見決策「版號、回復下限與文件」；05 部署之後回復沒有效果。
