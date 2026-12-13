## Context

一般任務由照片函式（`app.lambda_handler`）處理。提交時 `jobs.service.create` 寫入 `processing` 的任務文件，再以非同步自呼叫派送 `photos` worker（`extraction/naver.py` 的 `handle_extraction_worker`），worker 在 Lambda 裡用 Playwright 開 Chromium 擷取。問題與根本原因見 proposal：任務被 Lambda 中止後沒有人寫回失敗，一般任務也沒有期限；瀏覽器只在成功時關閉，被中止時留下的暫存檔與行程會留給同一個執行環境的下一次擷取。

現況的限制與既有決策：

- 照片函式設定（`infra/photo-resources.yaml`）：逾時 120 秒、記憶體 2048 MB、`EphemeralStorage` 512 MB，沒有 `EventInvokeConfig`。所以非同步呼叫採 Lambda 預設：函式出錯（含逾時）時再重試 2 次，第一次重試約在 1 分鐘後，第二次約在再 2 分鐘後；事件最多保留 6 小時。
- AI 任務已有完整的期限機制：Go 寫入 `expires_at`；Python 的狀態查詢與打包讀到逾期的 `processing` AI 任務時，以 ETag 條件寫入標成 `failed`，被搶先就重讀，最多 3 次（`add-go-agent-photo-parser` /「固定 S3 任務契約」）。
- 任務規則以具名例外回報，HTTP 對應留在入口（`02-split-python-backend-by-responsibility` /「任務規則以具名例外回報，HTTP 對應留在入口」）。模組依賴只能由上往下，只有 repository 匯入 `storage`（同一個 change /「模組邊界與依賴方向」）。
- 打包要求任務已完成，一般任務的拒絕訊息是「照片擷取尚未完成，請稍後再試。」與「照片擷取已失敗，無法打包，請重新提交文章。」（`unify-packaging-rules` /「打包前要求任務已完成，拒絕訊息依任務種類決定」）。
- `split-packaging-service` 的不做範圍寫明「不處理擷取留在 `/tmp` 的檔案（#97）」，那是該 change 的範圍限制，由這個 change 接手。
- 測試環境的 Python 日誌保留 14 天，所以 #98 的 4 個任務（2026-12-10）的日誌約到 2026-12-24 都還在。讀測試環境日誌要用 `naver-prod-deployer`；這組金鑰平時停用，要由帳戶擁有者用 `naver-root` 暫時啟用。

## Goals / Non-Goals

**Goals:**

- 每個一般任務都會在期限內離開 `processing`，不論 worker 是否被 Lambda 中止。
- worker 在被 Lambda 中止前自己寫回失敗，並留下擷取 log，方便事後查原因。
- Lambda 的非同步重試不會蓋掉已經結束的任務。
- 瀏覽器的暫存檔與行程不會跨擷取累積。每次擷取開始與結束時各印一行資源紀錄，部署後可用正式日誌確認。
- 查出 #98 的 4 個任務當時為什麼停住，記錄在任務裡。

**Non-Goals:**

- 不改照片函式的逾時、記憶體、`EphemeralStorage` 與非同步呼叫設定（`EventInvokeConfig`），理由見「不設定 EventInvokeConfig，不調高暫存空間」。
- 不改 Chromium 的啟動參數（`--single-process` 等）、擷取邏輯與等待時間，也不改圖片網址的抽取、去重與排序。
- 不改 AI 任務的期限、訊息與流程。
- 不改打包函式的暫存空間。打包已在 #101 移到打包服務函式，不再和擷取共用 `/tmp`。
- 不改 Web：Web 收到 `failed` 時已經顯示 `result.errors` 的訊息（`apps/web/src/lib/stores/use-blog-input-store.ts` 的 `toFailedJobError`）。
- 不處理兩個 worker 同時收到同一個事件的重複投遞（Lambda 非同步呼叫至少投遞一次）。行為和現在相同，最後寫入的結果為準。
- 不追查 Chromium 為什麼當掉。測試環境那次當掉沒有影響擷取結果（111 張照常完成），這個 change 只處理當掉留下的 core dump。

## Decisions

### 一般任務的期限是建立後 5 分鐘，舊任務以 created_at 推算

`jobs.service.create` 寫入 `expires_at = created_at + 300`。期限判斷用 `expires_at`（整數且不是布林值）；沒有時，用 `created_at + 300`（整數或浮點數且不是布林值）；兩者都沒有，就沒有期限。

- 理由：
  - 一次擷取最多跑 120 秒（函式逾時）。5 分鐘可以容納第一次執行，加上 Lambda 預設在約 1 分鐘後的第一次重試。
  - Web 輪詢約 10 分鐘才放棄（200 次 × 3 秒），5 分鐘讓使用者在 Web 放棄之前就看到失敗訊息。
  - 用 `created_at` 推算舊任務，#98 的 4 個任務與正式環境所有卡住的舊任務，被查詢時都會結束。
  - 這些數字都是設定值與文件寫的預設行為，不是量測值。
- 一般擷取正常要跑多久沒有量測，推測遠低於 100 秒。Playwright 的固定等待加總約 46 秒：`page.goto` 30 秒、等 `mainFrame` 5 秒、等圖片 10 秒、兩次 0.5 秒。能確認的是正式環境任務結果裡的 `elapsed_time`。期限只限制「結束的時間」，worker 的完成期限本來就受 120 秒逾時限制，所以這個決定不依賴這個推測。
- 替代方案：
  - 沿用 AI 任務的 8 分鐘。不採用：一般任務只有一次 120 秒的執行，8 分鐘離 Web 的 10 分鐘放棄點太近。
  - 舊任務沒有 `expires_at` 就永不逾期。不採用：#98 的舊任務會永遠停住。

### 逾期收斂沿用 AI 任務的條件寫入，規則放在 jobs.service

一般任務逾期收斂與 AI 任務共用同一條流程：讀取時取得 ETag，以 `jobs.repository.write_job_if_match` 條件寫入 `failed`；被搶先就重讀、重新判斷，最多 3 次。`get`（狀態查詢）與 `get_packageable`（打包入口與打包 worker）都先收斂再判斷。

- 例外與 HTTP 對應沿用既有表格：
  - 連續 3 次都被搶先、重讀後仍逾期時，`get` 拋 `JobConflictError`，狀態查詢回 503。
  - `get_packageable` 遇到同樣情況時，重讀已保存的狀態，拋 `JobNotReadyError(status, is_ai=False)`，打包回 409。
- 一般任務的期限欄位格式不對時，改用 `created_at` 推算，不拋 `MalformedJobError`。所以一般任務不會出現提到「AI」的格式錯誤訊息。
- 逾時結果的形狀與 AI 任務相同（`total_images` 等 6 個欄位，`errors` 只有一句訊息），所以 Web 不用改。訊息是「照片擷取逾時，請重新提交文章。」，對應 AI 任務的「AI 解析逾時，請重新提交文章。」。
- 理由：規則屬於任務，放在 `jobs.service` 才能讓狀態查詢與打包共用。這也延續「任務規則以具名例外回報，HTTP 對應留在入口」。
- 替代方案：讓打包那一邊自己判斷一般任務逾期。不採用：同一條規則會寫在兩處。

### worker 開始前先檢查任務，重試不會蓋掉已結束的任務

`handle_extraction_worker` 開始時，先經 `jobs.service` 讀出任務。下列情況不擷取，也不寫任何 S3 物件（任務文件與擷取 log 都不寫），只以 `helper.log_event` 印一行 `{"event": "extraction_skipped", "job_id": ..., "reason": ...}`：

- 任務不存在、狀態不是 `processing`：`reason` 是 `job_not_processing`（`get_processing` 對這兩種都回 `None`，分不出來）
- 完成期限已過：`reason` 是 `finishing_deadline_passed`

完成期限的算法見下一個決策。

- 理由：Lambda 預設的重試，會在任務已經被背景計時或收斂標成 `failed` 之後送來。不先檢查的話，重試可能把 `failed` 改回 `completed`，使用者看到的結果就會前後不一致。這和 AI 任務「重試或遲到的結果不能取代已保存的終態」一致。
- 任務不存在時，以前會照樣擷取、只是不寫回；現在連擷取都不做，省掉一次瀏覽器啟動。spec 的情境「Skip a job that no longer exists」據此修改。
- 取代（PR #122 的 `/code-review high`）：原本的寫法是略過時「只保存擷取 log」。擷取 log 的 S3 key 每個任務只有一個，略過時保存會把前一次執行留下的完整 log 換成只有「略過」一行，而那份往往是逾時時唯一的診斷資料：卡住的執行由背景計時保存 log 後，Lambda 逾時再重試；或同一個事件被重複投遞。改成略過時完全不寫 S3，略過本身以 `extraction_skipped` 印在 CloudWatch（測試環境沒開 `DEBUG_MODE`，`debug_print` 不會出現）。完成的 3.2、3.3 實作了舊寫法，由任務 8.1、8.2 補正。

### 以背景計時在完成期限前寫回失敗

worker 的完成期限 = min(呼叫結束時間, 任務期限) − 20 秒：
- 呼叫結束時間：worker 開始時的現在時間，加上 `context.get_remaining_time_in_millis()`。
- 20 秒：和 Go 的 `parserPublishReserve` 相同。

開始擷取時啟動一個 `threading.Timer`，在完成期限到時執行逾時處理。worker 與逾時處理以一把鎖與一個「已寫回」旗標決定誰負責寫任務文件：

- 逾時處理先取得寫回權，再依序做三件事：
  - 以逾時結果把任務標成 `failed`
  - 保存目前收集到的擷取 log
  - 在 Lambda 裡停止瀏覽器行程，讓主執行緒卡住的 Playwright 呼叫因連線中斷而結束
- 主執行緒擷取結束（回傳結果或拋出例外）時，也先取得寫回權。逾時處理已經寫回的話，就只記一筆 log、不寫任務文件。
- `finally` 取消計時器；逾時處理已經開始的話，最多等 10 秒讓它做完，再做 `end` 清理、保存擷取 log。
  - 理由（PR #122 的 `/code-review high`）：`cancel()` 只能取消還沒觸發的計時器。逾時處理停止瀏覽器，正是為了讓卡住的主執行緒結束，所以主執行緒常在逾時處理還在逐一停止行程時就回到 `finally`。不等的話 handler 先返回，Lambda 凍結執行環境，逾時處理剩下的工作會在下一次呼叫解凍時繼續，可能停掉下一個任務的瀏覽器，`debug_print` 也會混進下一個任務的 log。
  - 10 秒：完成期限比呼叫結束早 20 秒，等 10 秒後還留 10 秒做 `end` 清理與保存 log。逾時處理只有兩次 S3 寫入與一次 `/proc` 掃描，推測遠少於 10 秒（未量測；測試環境日誌可用逾時處理的 log 時間確認）。等不到時記一筆 log 照常繼續，行為和沒有等一樣。
  - 等完再保存 log，最後一份 log 就包含逾時處理的紀錄（兩者共用同一份 log list）。

- 理由：卡住的地方可能在 Playwright 的任何一步。`launch` 預設最多等 180 秒，比函式逾時還長；`browser.close` 沒有逾時參數。只調各步驟的逾時擋不住全部情況。背景計時不需要打斷主執行緒，在主執行緒完全卡住時也能寫回。
- 寫入不會和收斂衝突：完成期限比任務期限早至少 20 秒，而收斂只在任務期限之後才寫，兩者不會同時寫同一份文件。
- 替代方案：
  - 以 `SIGALRM` 在主執行緒拋出例外。不採用：例外會從 Playwright 同步 API 內部的事件迴圈冒出來，之後的狀態不可靠；主執行緒卡在系統呼叫時也不一定接得到。
  - 把擷取放到子行程，逾時就砍掉整組行程。不採用：要另外序列化結果與 log。Playwright 啟動瀏覽器時會讓它自成一個行程群組，砍子行程的群組也停不掉 Chromium，一樣要另外找出瀏覽器行程。

### dispatch 把 Lambda context 交給 worker

`workers.dispatch(event, worker_types, context)` 改成呼叫 `handler(event, context)`。兩個入口把自己收到的 context 傳進去，打包 worker 收下但不使用。

- 理由：擷取 worker 需要 `get_remaining_time_in_millis()` 才能算出完成期限。明確傳參數，比在模組層級另存「這次呼叫的期限」清楚。#115 剛處理過模組層級狀態跨呼叫殘留的問題。
- 測試替身 `tests/flow_fakes.py` 的 `lambda_context` 補上 `get_remaining_time_in_millis`。預設回傳 120 秒，可以指定別的值。

### 瀏覽器暫存檔集中到專用目錄，開始前與結束後刪除

擷取開始前，把 `TMPDIR` 設成 `<系統暫存目錄>/naver-extraction`，再啟動 `sync_playwright()`；driver 啟動後還原。

- driver（Node.js）啟動時繼承 Python 行程的環境變數。Playwright 文件寫明瀏覽器的環境變數預設是 driver 的 `process.env`，所以 Chromium 也會繼承。
- 擷取開始前與瀏覽器關閉後，都整個刪掉這個目錄。
- `download_images_from_naver_blog` 改成瀏覽器啟動後以 `try`／`finally` 關閉，提早 return 與例外都會走到。

- 理由：只要刪一個自己的目錄，不必猜 Playwright 與 Chromium 會在 `/tmp` 留下哪些名稱的檔案，也不會誤刪別人的檔案。
- 待確認：driver 是否真的把設定檔目錄建在 `TMPDIR` 底下，Chromium 的其他暫存檔是否也跟著過去，要在任務 1.2 用正式映像在本機實測。
  - 實測不符時，以 `/spectra-ingest` 改成刪除 `/tmp` 底下的已知名稱（例如 `playwright_chromiumdev_profile-*`、`playwright-artifacts-*`），而且只在 Lambda 裡刪。
  - 資源紀錄的 `largest_tmp_entries` 會顯示專用目錄以外留下了什麼。
- 替代方案：用 `launch_persistent_context(user_data_dir=...)` 指定設定檔目錄。不採用：只管得到設定檔目錄，管不到 driver 與 Chromium 的其他暫存檔，也要改動擷取流程的建立方式。
- 任務 1.2 實測：Playwright 與 Chromium 的暫存檔都在專用目錄裡。第一次部署到測試環境後，資源紀錄另外看到核心寫出的 core dump，見下一個決策。

### 瀏覽器不寫 core dump，留下的 core 檔只在 Lambda 裡刪除

第一次部署到測試環境後的資源紀錄（任務 7.1，實測）：一次正常完成的擷取之後，系統暫存目錄第一層多了 `core.chrome-headless.17`，檔案標示大小 1250586624 位元組；`tmp_used_bytes` 從擷取前的 8192 變成 271519744。之後同一個執行環境的擷取又寫出新的 core dump。

- 檔名是 `core.<程式名稱>.<行程編號>`：`chrome-headless` 是 `chrome-headless-shell` 被核心截成 15 個字元的程式名稱，17 是行程編號。這是 Linux 核心在行程當掉時寫的檔案，不是 Playwright 或 Chromium 的暫存檔，所以不受 `TMPDIR` 影響，專用目錄的清理刪不到。
- 核心寫檔案形式的 core dump 時，以當掉行程的 core dump 大小上限（`RLIMIT_CORE` 的 soft limit）為準，上限是 0 就不寫。

做法分兩層：

1. **不寫**：`download_images_from_naver_blog` 在 driver 啟動的同一段時間（和 `TMPDIR` 相同），把 `RLIMIT_CORE` 的 soft limit 設成 0，hard limit 不變；driver 啟動後還原成原本的 soft limit。
   - 行程建立時會繼承上限，driver 繼承 0，Chromium 由 driver 啟動，也是 0。
   - 還原只影響 Python 行程自己，driver 已經帶著 0 在執行。
   - 降低 soft limit 不需要權限，設定或還原失敗時只記進擷取 log，照常啟動 driver（和現在一樣會寫 core dump，不會更糟）。
2. **刪掉已經留下的**：在 Lambda 裡（判斷方式和停止行程相同），每次清理也刪掉系統暫存目錄第一層、名稱以 `core.` 開頭的一般檔案（不跟隨符號連結、不刪資料夾），刪掉的大小加進 `removed_bytes`。
   - 這處理部署前就已經寫在執行環境裡的檔案，也處理第 1 層沒有生效的情況。
   - Lambda 的 `/tmp` 只有這支函式在用，所以刪 `core.` 檔案不會誤刪別人的東西；開發機與 CI 的系統暫存目錄可能有別的程式留下的同名檔案，所以那裡不刪。

- 大小的算法：`removed_bytes` 沿用「檔案大小的加總」（`lstat` 的 `st_size`），和專用目錄一致。core dump 是稀疏檔案，標示大小（約 1.25 GB）遠大於實際佔用（約 260 MB），所以 `removed_bytes` 可能大於 `tmp_used_bytes` 的減少量；實際佔用看 `tmp_used_bytes`。
- 待確認：測試環境的 core dump 形式。如果核心設定成把 core dump 交給另一個程式（core_pattern 以 `|` 開頭），soft limit 0 擋不住。檔名的形式顯示是寫檔案，重新部署後由任務 7.1 確認：正常完成的擷取，`end` 紀錄的 `largest_tmp_entries` 沒有 `core.` 項目。即使第 1 層沒有生效，第 2 層仍會在下一次擷取開始前刪掉。
- 替代方案：
  - 加 Chromium 參數關掉當機回報（例如 `--disable-breakpad`）。不採用：core dump 是核心寫的，不是 Chromium 的當機回報程式，參數管不到；Non-Goals 也不改 Chromium 參數。
  - 只在清理時刪 core 檔，不設上限。不採用：一次擷取中途寫出的 core dump 就佔掉 `/tmp` 一半，在同一次擷取裡就可能用完空間；不寫才是移除原因。
  - 調高 `EphemeralStorage`。不採用：只是緩解，見「不設定 EventInvokeConfig，不調高暫存空間」。

### 停止留下的瀏覽器行程，只在 Lambda 裡做

擷取開始前與瀏覽器關閉後，掃描 `/proc/<pid>/cmdline`，停止（SIGKILL）命令列提到下列任一路徑的行程，不包括自己：

- `PLAYWRIGHT_BROWSERS_PATH`（正式映像是 `/ms-playwright`）
- Playwright 套件內附的 driver 目錄

只有 `AWS_LAMBDA_FUNCTION_NAME` 存在時才做。

- 理由：Lambda 同一個執行環境一次只跑一個呼叫，所以擷取開始時找到的這類行程，一定是之前的呼叫留下的。在開發機或 CI 上不停止任何行程，避免停掉開發者自己的瀏覽器。
- 測試以替身取代 `/proc` 根目錄與停止行程的函式，不會碰到真的行程。

### 資源紀錄以 helper.log_event 印出

每次清理後印一行 `extraction_resources`，欄位見 spec。用 `helper.log_event`，不受 `DEBUG_MODE` 控制，也會收進擷取 log。

- 理由：
  - 測試環境沒有開 `DEBUG_MODE`，`debug_print` 的內容不會出現在 CloudWatch。
  - 一行 JSON 方便以 `filter-log-events` 篩選。
  - 沿用 `log-ignored-worker-events` 以 `helper.log_event` 印出 `worker_event_ignored` 的做法。
- 量測或清理失敗只記 log，量不到的欄位填 `null`，不影響擷取結果。

### 不設定 EventInvokeConfig，不調高暫存空間

- `EventInvokeConfig`：維持 `log-ignored-worker-events` 的不做範圍。
  - 那是該 change 的範圍限制，這裡另有兩個理由：
    - 兩個 CloudFormation 執行角色（`infra/account-bootstrap.yaml` 的 `naver-cfn-exec-prod`、`naver-cfn-exec-test`）沒有 `lambda:PutFunctionEventInvokeConfig`。要設定得先改帳戶基礎模板並部署，是另一條發版線。
    - worker 開始前的檢查已經讓重試無害；重試還可能換到乾淨的執行環境，救回一次因環境累積而失敗的擷取。
- `EphemeralStorage`：#97 的範圍要求評估是否調高。決定先不調高。
  - 清理已經處理累積的原因；調高只是緩解，超過 512 MB 的部分也要另外計費。
  - 部署後看資源紀錄的 `tmp_used_bytes`；清理後仍然偏高，再另開 issue 調整。

### 以 Playwright 替身驗證瀏覽器在每條路徑都會關閉

`download_images_from_naver_blog` 的新測試，用假的 `sync_playwright` 物件組出各種頁面行為，檢查三件事：

- `browser.close()` 只被呼叫一次
- 專用目錄已刪除
- driver 啟動當下的 `TMPDIR` 是專用目錄

- 理由：`01-cover-python-backend-flows` 的不做範圍是不測真的瀏覽器與 Naver 頁面，替身測試仍在這個範圍之外。真實瀏覽器的行為由任務 1.2 在本機實測。

## Implementation Contract

**行為（使用者與維運看得到的）**

- 新的一般任務文件多一個 `expires_at`（`created_at` + 300，UTC 秒）。
- 一般任務過了期限仍是 `processing` 時：
  - 狀態查詢回 HTTP 500、`status: "failed"`、`result.errors: ["照片擷取逾時，請重新提交文章。"]`，Web 照常顯示這句訊息。
  - 要求打包回 HTTP 409「照片擷取已失敗，無法打包，請重新提交文章。」。
- 擷取卡住時，任務在 worker 開始後約 100 秒（呼叫剩 120 秒時）變成 `failed`，擷取 log 照常寫到 `jobs/{job_id}/{job_id}_logs.json`。
- 照片函式的日誌每次擷取多兩行 `extraction_resources`（`phase` 為 `start` 與 `end`）；worker 略過任務時改印一行 `extraction_skipped`，不寫 S3。

**介面與資料形狀**

- `jobs.service`：
  - 一般任務的有效時間常數為 300 秒，逾時訊息常數為「照片擷取逾時，請重新提交文章。」。
  - 提供兩個函式：一個算出任務期限（沒有期限時回傳 `None`）；一個依任務文件與現在時間組出逾時結果，供收斂與 worker 的逾時處理共用。
  - 提供 worker 開始前讀取任務的函式：任務存在且為 `processing` 時回傳任務文件，否則回傳 `None`，不收斂、不寫入。
  - `get` 與 `get_packageable` 對一般任務也做收斂，例外種類不變。
- `workers.dispatch(event, worker_types, context)`：worker 函式的參數改成 `(event, context)`。
- `extraction/browser_cleanup.py`（新）提供：
  - 刪除專用目錄並回報刪除的大小
  - 在 Lambda 裡刪除系統暫存目錄第一層的 `core.` 檔案，大小併入 `removed_bytes`
  - driver 啟動期間把 `RLIMIT_CORE` 的 soft limit 設成 0、之後還原的 context manager（給 `extraction/naver.py` 使用）
  - 停止留下的瀏覽器行程並回報數量（只在 Lambda 裡做）
  - 量測暫存空間並以 `helper.log_event` 印出資源紀錄
  - 專用目錄的路徑、`/proc` 根目錄與停止行程的函式都可以在測試中替換。
- `extraction/naver.py`：
  - `download_images_from_naver_blog(blog_url)` 的簽名與回傳形狀不變，瀏覽器在每條路徑都會關閉，driver 啟動時 `TMPDIR` 指向專用目錄、`RLIMIT_CORE` 的 soft limit 是 0，啟動後兩者都還原。
  - `handle_extraction_worker(event, context)` 依序做五件事：
    1. 開始前檢查任務；略過時只印 `extraction_skipped`，不寫任何 S3 物件，直接結束
    2. 清理，印出 `start` 資源紀錄
    3. 啟動背景計時並擷取
    4. 決定寫回權並寫入結果
    5. 取消計時器、等候已開始的逾時處理（最多 10 秒），清理並印出 `end` 資源紀錄，保存 log

**失敗模式**

- 刪除、停止行程或量測失敗：記進擷取 log，欄位填 `null`，擷取照常進行。
- 設定或還原 `RLIMIT_CORE` 失敗：記進擷取 log，照常啟動 driver。
- 等候逾時處理超過 10 秒：記進擷取 log，照常做 `end` 清理與保存 log。
- 逾時處理寫入 S3 失敗：記進 log。主執行緒之後也不會再寫任務文件，任務等讀取時再由期限收斂。
- 收斂的條件寫入連續被搶先：狀態查詢回 503，打包依已保存的狀態回 409。

**驗收**

- 新測試全部經由 `app.lambda_handler` 或 `packager_app.lambda_handler`，或直接呼叫擷取函式（瀏覽器關閉的替身測試），涵蓋 spec 的每個情境。
- 修改前，逾期查詢與擷取卡住的測試會失敗。
- 後端完整 `unittest`、`ruff check`、`ruff format --check` 在 devcontainer 通過。
- 部署後的驗收見任務 7。

**範圍**

- 在範圍內：
  - `jobs.service` 的期限與收斂
  - 擷取 worker 的開始前檢查、背景計時、瀏覽器清理與資源紀錄
  - driver 啟動時的 core dump 上限，以及 Lambda 裡 `core.` 檔案的刪除
  - `dispatch` 傳入 context
  - 測試替身補上剩餘時間
  - `apps/backend/CLAUDE.md` 的說明
  - 後端版號 patch
- 不在範圍內：Non-Goals 列出的所有項目，以及 `infra/` 底下的任何檔案。

## Risks / Trade-offs

- [`TMPDIR` 沒有把瀏覽器的暫存檔全部帶到專用目錄] → 任務 1.2 先在本機用正式映像實測。不符時以 `/spectra-ingest` 改成刪除已知名稱，資源紀錄的 `largest_tmp_entries` 會顯示漏掉的項目。
- [Lambda 的核心把 core dump 交給另一個程式，soft limit 0 擋不住] → 檔名形式顯示是寫檔案；重新部署後由任務 7.1 確認 `end` 紀錄沒有 `core.` 項目。即使擋不住，Lambda 裡的清理仍會在下一次擷取開始前刪掉。
- [刪掉別的程式留下的 `core.` 檔案] → 只在 Lambda 裡刪，只刪系統暫存目錄第一層的一般檔案。
- [停止行程時誤停正在用的行程] → 只在 Lambda 裡做。Lambda 同一個執行環境一次只跑一個呼叫，擷取開始時不會有正在用的瀏覽器；結束時瀏覽器已經關閉。
- [逾時處理停止瀏覽器後，主執行緒仍然卡住] → 任務已經寫回並保存 log，Lambda 在 120 秒時中止呼叫。之後的重試在開始前的檢查看到 `failed`，直接結束。
- [Lambda 在呼叫結束後凍結執行環境，計時器沒取消] → `finally` 一定取消計時器。主執行緒卡住時，Lambda 逾時會重設執行環境，計時器也跟著消失。
- [逾時處理已經開始，handler 先返回，剩下的工作延續到下一次呼叫] → `finally` 最多等 10 秒讓它做完；等不到時記 log。
- [既有測試裡建立時間很舊的 `processing` 一般任務，用真實時鐘時會被判定逾期] → 實作時把這些測試改成固定時鐘或較新的 `created_at`。這是預期的行為改變，不是退化。
- [一般任務缺少 ETag 時拋 `MalformedJobError`，狀態查詢回的訊息提到「AI」] → S3 的 GetObject 一定回傳 ETag，實際上不會發生，這裡不另外處理。
- [同一個事件被投遞兩次，兩個 worker 都通過開始前的檢查] → 和現在相同，最後寫入的結果為準，列在 Non-Goals。

## Migration Plan

1. 照常經 Backend CD 部署，不需要搬資料：`expires_at` 是新增欄位，舊任務以 `created_at` 推算期限。
2. 部署後，正式環境裡已經卡住的一般任務，下次被查詢或要求打包時會變成 `failed`。
3. 還原：改回上一版即可。上一版不讀 `expires_at`，已經收斂成 `failed` 的任務維持 `failed`。

## Open Questions

- #98 的 4 個任務當時是逾時、記憶體用完，還是其他原因中止？任務 1.1 查測試環境的 CloudWatch Logs。需要使用者同意以 `naver-root` 暫時啟用 `naver-prod-deployer`。查到的結果不影響這個 change 的設計。
