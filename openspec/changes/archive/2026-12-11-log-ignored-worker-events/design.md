## Context

- 兩支 Lambda 函式共用同一個映像：照片函式（入口 `app.lambda_handler`）只執行 `photos` worker，打包服務函式（入口 `packager_app.lambda_handler`）只執行 `package` worker。兩個入口收到含 `_async_worker` 的事件時，都交給 `workers.dispatch(event, WORKER_TYPES)`。
- `workers.dispatch` 遇到三種情況會直接結束、不留下任何紀錄：`_worker_type` 不是字串；類型不在入口負責的集合裡；類型在集合裡，但沒有任何已載入的 worker 模組註冊它。
- 現有的紀錄方式（`apps/backend/src/helper.py`）：
  - `debug_print`、`log_entry`：只在 `DEBUG_MODE` 開啟時印出，而且是純文字或 Python dict 的寫法，CloudWatch Logs Insights 無法依欄位篩選。正式環境開著 `DEBUG_MODE`，測試環境沒有。
  - `log_event`：一律以 `print(json.dumps(entry, ensure_ascii=False))` 印出一行純 JSON，同時收進 log list（多一個 `timestamp`）。由 `unify-packaging-rules` 的「被擋的主機以 JSON 紀錄」決定，目前只用在 `image_host_blocked`（`packager/fetcher.py`）。`ensure_ascii=False` 讓中文、韓文等字元保持可讀，`tests/test_helper_log_event.py` 的 `test_keeps_non_ascii_characters_readable` 看守這一點。
- 兩個 worker（`extraction/naver.py` 的擷取 worker、`packager/worker.py` 的打包 worker）開始時都會先呼叫 `helper.clear_logs()`，結束時才把 log list 寫進 S3。
- 打包服務拆分（`split-packaging-service`，#65）的第三個 PR 提早合併時，只能靠檢查 S3 的打包文件確認沒有事件被忽略。
- 實作 1.1 時實測（2026-12-11，devcontainer，標準輸出是管線、`sys.stdout` 的編碼是 `utf-8`、錯誤處理是 `surrogateescape`）：事件的 `job_id` 是落單的代理字元 `"\ud800"` 時，`json.dumps(..., ensure_ascii=False)` 成功，但 `print` 寫到標準輸出時拋出 `UnicodeEncodeError`，`dispatch` 因此拋錯而不是回傳 `None`。單元測試用 `io.StringIO` 擷取輸出，`StringIO` 不做編碼，所以測不出來。

## Goals / Non-Goals

**Goals:**

- 每次入口忽略一個 worker 事件，函式的日誌群組都留下一行可依欄位篩選的 JSON 紀錄，寫明原因、類型與事件的識別碼。
- 兩個入口與日後新增的入口都自動有這行紀錄，不必各自加。
- 印紀錄不會因為事件內容而拋錯：識別碼含 UTF-8 無法編碼的字元時，照樣印出一行合法的 JSON。

**Non-Goals:**

- 不改忽略的行為：照樣不寫 S3、不呼叫函式、不拋錯、回傳 `None`。不改哪個入口執行哪些類型。
- 不加 CloudWatch 指標篩選或告警。要不要對 `worker_event_ignored` 設告警，等之後有實際紀錄再決定。
- 不設定 `EventInvokeConfig`（非同步事件的保留時間與重試次數）。
- 不處理其他靜默結束的地方（例如路由找不到時回 404，那已經是看得到的 HTTP 回應）。
- 不改 `debug_print`、`log_entry` 與寫進 S3 的 log 檔格式；只改 `log_event` 印到標準輸出的那一行。

## Decisions

### 在 workers.dispatch 記錄忽略的事件

紀錄寫在 `workers.dispatch` 裡三個忽略的分支，不在兩個入口各自寫。

- 理由：忽略是 `dispatch` 決定的，只有它知道是哪一種原因（類型不是字串、不負責、沒有註冊）。兩個入口共用它，日後新增的入口也自動有紀錄。
- 替代方案：讓 `dispatch` 回傳「有沒有執行」，由入口決定要不要記錄。不採用：每個入口都要記得寫，漏寫時又回到現在的問題。

### 以 helper.log_event 印出 worker_event_ignored 紀錄

沿用 `helper.log_event`，`event` 欄位是 `worker_event_ignored`，和 `unify-packaging-rules` 的「被擋的主機以 JSON 紀錄」用同一個欄位區分紀錄種類（Go 的 `apps/backend-go/observability.go` 也是 `event`）。

- 理由：不受 `DEBUG_MODE` 影響，測試環境沒開也看得到；印出的是純 JSON，可以用 Logs Insights 以 `event = "worker_event_ignored"` 篩選。
- `log_event` 同時會把這筆收進 log list。這不會混進擷取或打包的 log：兩個 worker 開始時都先清空 log list。log list 在同一個執行環境裡會累積，這和照片函式每個 API 請求的 `debug_print` 一樣是既有行為，執行環境回收時就清掉。
- 替代方案：只印出、不收進 log list（新增一個只 `print` 的函式）。不採用：多一個幾乎相同的函式，好處只有少一筆最多幾百位元組的記憶體（估計值，依欄位長度而定，未實測）。

### 紀錄的欄位：reason、worker_type、accepted_types 與識別碼

欄位見 spec 的 Requirement「Async worker dispatch supports package type」：

- `reason` 分成 `invalid_type`、`not_accepted`、`not_registered` 三種。查紀錄時才分得出是「送錯了」（例如過渡期的舊事件）還是「設定漏了」（類型列進入口、但忘了匯入 worker 模組）。
- `worker_type` 照 `dispatch` 的讀法記錄：沒帶時記成 `photos`，因為 `dispatch` 就是把它當成 `photos` 判斷的；不是字串時記成 `null`。
- `accepted_types` 由小到大排序，同一個入口每次印出的順序都一樣。
- `job_id`、`package_id` 只在事件裡是字串時才帶，用來對回 S3 的任務或打包文件。不記錄整個事件：事件可能帶 `blog_url` 等其他欄位，紀錄只留查詢需要的識別碼。
- 這樣紀錄裡的值都是字串、字串陣列或 `null`，`json.dumps` 一定成功。但「印出時一定不拋錯」這個原本的前提，已被 1.1 的實測推翻：字串含落單的代理字元時，寫到標準輸出才會失敗。改由下一個決策處理。

### helper.log_event 把 UTF-8 無法編碼的字元印成 JSON 跳脫

`log_event` 先照舊以 `json.dumps(entry, ensure_ascii=False)` 組出一行，再以 `.encode("utf-8", "backslashreplace").decode("utf-8")` 轉換後印出。收進 log list 的內容不變，仍是傳入的原值加上 `timestamp`。

- 理由：錯誤發生在共用的 `log_event`，修在這裡，`worker_event_ignored` 與 `image_host_blocked` 兩種紀錄都不會再因內容拋錯。UTF-8 只有代理字元（U+D800–U+DFFF）無法編碼，這些字元都在 U+FFFF 以內，`backslashreplace` 會把它們寫成 `\udXXX`，正好是 JSON 的 `\u` 跳脫寫法；`json.dumps` 已把原本的反斜線寫成 `\\`，所以插入的跳脫不會和前後文字黏在一起。整行仍是合法 JSON，`json.loads` 解回的內容等於原本的欄位（2026-12-11 以含 `\`、`\ud800` 與韓文的字串實測，解回的內容相同、韓文沒有被跳脫）。
- 會改變的呼叫端：`workers.dispatch`（`worker_event_ignored`）與 `packager/fetcher.py`（`image_host_blocked`）。兩者只在欄位含代理字元時印出的文字不同，以前是拋錯，現在是印出跳脫；其他情況印出的文字一字不變。
- 替代方案：
  - 改成 `ensure_ascii=True`：不採用，中文、韓文都會變成 `\uXXXX`，失去可讀性，也違反 `test_keeps_non_ascii_characters_readable`。
  - 在 `print` 外面攔 `UnicodeEncodeError` 後不印：不採用，紀錄會不見，又回到「忽略時沒有紀錄」。
  - 只在 `workers.py` 記錄前先清理字串：不採用，只擋住一條路，`image_host_blocked` 仍會拋錯，而且紀錄的值不再是原樣。

### 版號：後端 patch

後端從 2.1.2 升到 2.1.3（`uv version --bump patch`）。只多了日誌紀錄，對使用者可見的行為不變。

## Implementation Contract

**行為：**

- 照片函式或打包服務函式忽略一個 worker 事件時，該函式的日誌群組多一行 JSON 紀錄；`DEBUG_MODE` 有沒有設定都一樣。
- 函式的回傳值、S3 讀寫與 Lambda 呼叫都和現在相同。
- 執行 worker 的事件不印這行紀錄。
- `helper.log_event` 印出的那一行只含 UTF-8 能編碼的字元：落單的代理字元寫成 JSON 的 `\uXXXX` 跳脫，`json.loads` 解回的內容等於傳入的欄位；其他字元（包括中文、韓文）照舊原樣印出。

**介面與資料形狀：**

- `workers.dispatch(event, worker_types)` 的簽名與回傳值不變。
- 三種忽略情況各以 `helper.log_event` 印出一行，內容是 `{"event": "worker_event_ignored", "reason": ..., "worker_type": ..., "accepted_types": [...], "job_id"?: ..., "package_id"?: ...}`，欄位規則照 spec。
- `worker_types` 是字串時照舊拋出 `TypeError`，不印紀錄（這是呼叫端寫錯，不是忽略事件）。
- `helper.log_event(entry)` 的簽名不變；收進 log list 的內容不變。

**驗收：**

- `apps/backend/tests/test_workers.py`：
  - 三種原因各印出一行，內容符合 spec；`DEBUG_MODE` 沒設定時也印。
  - 執行 worker 時不印。
  - `job_id` 不是字串時不帶這個欄位。
  - `worker_types` 是字串時拋出 `TypeError`，不印紀錄。
  - 標準輸出以嚴格的 UTF-8 編碼時，`job_id` 是 `"\ud800"` 的事件被忽略、回傳 `None`、印出剛好一行，解析後的 `job_id` 等於 `"\ud800"`。
- `apps/backend/tests/test_helper_log_event.py`：標準輸出以嚴格的 UTF-8 編碼時（`io.TextIOWrapper(io.BytesIO(), encoding="utf-8")`，不能用不做編碼的 `io.StringIO`），值含 `"\ud800"` 的 entry 不拋錯、印出剛好一行、行內是 `\ud800` 跳脫文字、解析後等於 entry；修正前這個測試因 `UnicodeEncodeError` 失敗。既有測試照舊通過。
- 入口層級的測試（`apps/backend/tests/test_packager_service.py`、`apps/backend/tests/test_package_forwarding.py`、`apps/backend/tests/test_packaging_flow.py`）：
  - spec 範例表「Ignored worker events」的每一列，入口都印出剛好一行，欄位相符；既有的「不寫 S3、不呼叫函式、文件沒有改動」斷言照舊。
  - 打包服務執行 `package` worker 的測試確認沒有印這行紀錄。
- 測試以 `contextlib.redirect_stdout` 擷取印出的內容，再用既有的 `flow_fakes.event_json_lines` 挑出 `event` 是 `worker_event_ignored` 的行（`image_host_blocked` 的測試已經這樣用）。
- devcontainer 內的後端 `unittest`、`ruff check`、`ruff format --check` 都通過。
- 測試環境演練：兩支測試函式各收到一個它不負責的 worker 事件後，各自的日誌群組都查得到這行紀錄；另外送一個 `job_id` 是 `"\ud800"` 的事件給照片函式，記錄 Lambda 是否接受這個內容，接受時確認回 `null`、沒有 `FunctionError`。

**範圍：**

- 範圍內：
  - `workers.dispatch` 與它的 docstring。
  - `helper.log_event` 印出的那一行與它的 docstring。
  - 兩個入口提到「忽略」的 docstring 與註解。
  - 上面列的測試。
  - 文件：`apps/backend/CLAUDE.md`、三份後端 README、`infra/README.md` 的提早合併檢查。
  - 後端版號。
- 範圍外：告警與指標、`EventInvokeConfig`、改變哪個入口執行哪些類型、`debug_print` 與 `log_entry` 的格式、寫進 S3 的 log 檔格式。

## Risks / Trade-offs

- [有人大量送入不負責的 worker 事件，日誌量變大] → 每筆紀錄約 150–250 位元組（估計值，依識別碼長度而定，可以在測試環境演練時看實際長度）。只有過渡期的舊事件或手動送的事件會被忽略，正常流程不會產生；正式環境的日誌保留 7 天。
- [紀錄收進 log list，同一個執行環境裡會累積] → 兩個 worker 開始時都會清空；累積量和照片函式每個 API 請求的 `debug_print` 同等級，執行環境回收時就清掉。
- [單元測試與流程測試擷取標準輸出，可能抓到其他印出的內容] → 以 `flow_fakes.event_json_lines` 只挑 `event` 是 `worker_event_ignored` 的 JSON 行，其他行（例如 `[DEBUG]` 開頭的文字）略過。
- [事件的識別碼含落單的代理字元，印紀錄時拋錯] → 由「helper.log_event 把 UTF-8 無法編碼的字元印成 JSON 跳脫」處理。會被忽略的 worker 事件只來自能直接呼叫函式的人（擁有者，或過渡期由舊版函式排入的事件），使用者的 HTTP 請求放在事件的 `body` 欄位，不會變成頂層的 worker 事件，所以實際風險低。Lambda 的呼叫 API 是否接受含 `"\ud800"` 的內容、Lambda 映像的標準輸出編碼，都還沒在 AWS 上實測，由 2.1 的演練確認。
- [`log_event` 印出的文字與 log list 的內容在代理字元時不同] → 印出的是跳脫文字，log list 是原值；兩者解析後相同，不影響查詢。

## Migration Plan

1. 一個 PR（後端 2.1.3）。合併前以 Deploy Test 部署分支到測試環境，對兩支測試函式各直接送一個它不負責的 worker 事件，以 CloudWatch Logs Insights 確認紀錄；另外對照片函式送一個 `job_id` 是 `"\ud800"` 的事件，確認不會讓函式出錯。直接呼叫函式要用哪個 AWS profile，先經擁有者同意。
2. 合併後由 Backend CD 部署到正式環境，確認 `backend-v2.1.3` 發布、正式照片函式與打包服務函式都更新成新的映像。正式環境不另外送事件測試。
3. 回復：revert 這個 PR 並升版號部署，忽略事件時就回到不留紀錄，`log_event` 也回到遇到代理字元會拋錯，其他行為不受影響。
