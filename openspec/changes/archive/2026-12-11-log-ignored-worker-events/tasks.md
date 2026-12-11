## 1. 實作與測試

- [x] 1.1 `workers.dispatch` 在三種忽略情況各印出一行 `worker_event_ignored` 紀錄（設計：在 workers.dispatch 記錄忽略的事件、以 helper.log_event 印出 worker_event_ignored 紀錄、紀錄的欄位：reason、worker_type、accepted_types 與識別碼；spec：Requirement「Async worker dispatch supports package type」）。
  - 三種情況與 `reason`：`_worker_type` 有帶但不是字串時 `invalid_type`、`worker_type` 記成 `null`；類型不在 `worker_types` 時 `not_accepted`；類型在 `worker_types`、但 `_registry` 沒有註冊時 `not_registered`。沒帶 `_worker_type` 時 `worker_type` 記成 `photos`。
  - `accepted_types` 是 `sorted(worker_types)`；`job_id`、`package_id` 只在事件裡是字串時才放進紀錄。
  - 執行 worker 時不印；`worker_types` 是字串時照舊拋出 `TypeError`，不印。忽略時照舊回傳 `None`、不拋錯。
  - `dispatch` 的 docstring，以及 `app.py`、`packager_app.py` 裡提到「忽略」的 docstring 與註解，改成「忽略並印出 `worker_event_ignored` 紀錄」。
  - `apps/backend/tests/test_workers.py` 的 `DispatchTests`：以 `contextlib.redirect_stdout` 擷取輸出，並以 `mock.patch.dict(os.environ)` 拿掉 `DEBUG_MODE`。
    - 既有的忽略測試（不在集合、沒帶類型、沒註冊、不是字串）各確認剛好一行，欄位符合上面的規則。
    - 執行 worker 的測試與 `TypeError` 的測試確認沒有這行。
    - 新增一個測試，對應 spec 情境「Log a worker type that no loaded module registers」：`job_id` 是 `7`，紀錄不帶 `job_id`。
  - 驗證：devcontainer 內 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`ruff check`、`ruff format --check` 都通過。
- [x] 1.2 [after: 1.1] 兩個入口忽略 worker 事件時，入口層級的測試確認各印出剛好一行紀錄、欄位符合 spec 範例表「Ignored worker events」（spec：Requirement「Async worker dispatch supports package type」的三個情境）。
  - 擷取輸出用 `contextlib.redirect_stdout`，挑紀錄用既有的 `flow_fakes.event_json_lines(output, "worker_event_ignored")`，解析後與預期的欄位比對。
  - `apps/backend/tests/test_packager_service.py` 的 `WorkerEventsTest`：
    - `IGNORED_WORKER_EVENTS` 的三列各帶預期欄位，`accepted_types` 是 `["package"]`。
    - `test_any_async_worker_value_marks_a_worker_event` 的事件各確認一行：類型是 `["package"]` 的那一筆是 `invalid_type`，其餘是 `not_accepted`。
    - `test_run_the_package_worker_from_a_worker_event` 確認沒有這行。
  - `apps/backend/tests/test_package_forwarding.py` 的 `IgnoredWorkerEventTest`：`IGNORED_PHOTO_EVENTS` 每一列帶預期欄位，`accepted_types` 是 `["photos"]`。`non_string_type` 是 `invalid_type`、`worker_type` 為 `null`；`async_worker_false` 是 `not_accepted`、`thumbnail`；`package_type` 帶 `job_id` 與 `package_id`。
  - `apps/backend/tests/test_packaging_flow.py` 的 `test_ignore_unknown_worker_type`：兩個子測試各確認一行 `not_accepted`、`thumbnail`、`["photos"]`、`job_id`。
  - 既有的「不寫 S3、不呼叫函式、文件沒有改動」斷言全部保留。測試上方的 `spectra-scenario` 標註照舊（情境層級與範例層級各一行）。
  - 驗證：devcontainer 內後端 `unittest`、`ruff check`、`ruff format --check` 都通過。
- [x] 1.3 [after: 1.2] 文件寫明忽略時會留下 `worker_event_ignored` 紀錄，後端升到 2.1.3（設計：版號：後端 patch）。
  - `apps/backend/CLAUDE.md`：`workers.dispatch` 的說明、兩個入口的說明、「新增路由方式」裡「背景事件都會被靜默略過」的提醒，改成忽略時印出 `worker_event_ignored`，並寫出欄位與可用 Logs Insights 以 `event = "worker_event_ignored"` 查詢；測試段落補上 `test_workers.py` 與入口測試會檢查這行紀錄。
  - `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`：在「被擋圖片主機的紀錄」旁補一項「被忽略的 worker 事件的紀錄」，說明兩支函式各寫在自己的日誌群組。
  - `infra/README.md`：「打包服務拆分的部署順序」的提早合併檢查補一句：交出 worker 的函式會對忽略的事件印出 `worker_event_ignored`，可以在它的日誌群組查詢，和檢查打包文件互相印證。
  - 在 `apps/backend` 執行 `uv version --bump patch --no-sync`，`pyproject.toml` 與 `uv.lock` 都是 2.1.3。
  - 驗證：內容審查；devcontainer 內後端 `unittest`（含 `tests/test_build_config_versions.py` 檢查兩處版號一致）通過。

- [x] 1.4 [after: 1.3] `helper.log_event` 印出的那一行只含 UTF-8 能編碼的字元：落單的代理字元寫成 JSON 的 `\uXXXX` 跳脫，整行仍是合法 JSON，`json.loads` 解回的內容等於傳入的欄位；中文、韓文等其他字元照舊不跳脫（設計：helper.log_event 把 UTF-8 無法編碼的字元印成 JSON 跳脫；spec：Requirement「Async worker dispatch supports package type」的情境「Log an ignored event whose identifier UTF-8 cannot encode」）。
  - 做法：照舊以 `json.dumps(entry, ensure_ascii=False)` 組出一行，再以 `.encode("utf-8", "backslashreplace").decode("utf-8")` 轉換後印出；收進 log list 的內容不變。docstring 寫明為什麼要轉換。
  - 測試擷取輸出時，標準輸出要換成以嚴格的 UTF-8 編碼的 `io.TextIOWrapper(io.BytesIO(), encoding="utf-8")`，讀取前先 `flush`；`io.StringIO` 不做編碼，測不出這個錯誤。
  - `apps/backend/tests/test_helper_log_event.py`：新增測試，值含 `"\ud800"` 的 entry 不拋錯、印出剛好一行、行內是 `\ud800` 跳脫文字、`json.loads` 解回的內容等於 entry。修正 `helper.log_event` 前先跑一次，確認這個測試因 `UnicodeEncodeError` 失敗。既有的 `test_keeps_non_ascii_characters_readable` 照舊通過。
  - `apps/backend/tests/test_workers.py`：新增一個 `DispatchTests` 的測試，對應新情境。`dispatch({"_async_worker": True, "_worker_type": "thumbnail", "job_id": "\ud800"}, frozenset({"photos"}))` 回傳 `None`、不執行 worker、印出剛好一行，解析後等於 `{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "\ud800"}`。測試上方加 `spectra-scenario` 標註。
  - `apps/backend/CLAUDE.md` 的「共用基礎設施」裡 `src/helper.py` 的說明補一句：`log_event` 印出時把 UTF-8 無法編碼的字元寫成 `\uXXXX` 跳脫，所以印紀錄不會因內容拋錯。
  - 驗證：devcontainer 內後端 `unittest`、`ruff check`、`ruff format --check` 都通過。

## 2. 測試環境演練與上線

- [x] 2.1 [after: 1.4] 測試環境演練：兩支測試函式忽略事件時，各自的日誌群組查得到 `worker_event_ignored` 紀錄。
  - 以 Deploy Test 部署這個分支到測試環境。觸發 Deploy Test，與直接呼叫函式要用哪個 AWS profile，都先經擁有者同意。
  - 以 `RequestResponse` 直接呼叫兩支函式：
    - `test-photo-resources-python-photo-parser` 收 `{"_async_worker": true, "_worker_type": "package", "package_id": "rehearsal-p1", "job_id": "rehearsal-job"}`。
    - `test-photo-resources-python-packager` 收 `{"_async_worker": true, "_worker_type": "photos", "job_id": "rehearsal-job", "blog_url": "https://blog.naver.com/a/1"}`。
    - `test-photo-resources-python-photo-parser` 再收 `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "\ud800"}`（`job_id` 是落單的代理字元），確認 1.4 的修正在 Lambda 上也有效。
  - 驗證：前兩次呼叫都回 `null`、沒有 `FunctionError`。CloudWatch Logs Insights 以 `event = "worker_event_ignored"` 在兩個日誌群組各查到一行，欄位與 spec 規則相符：照片函式是 `not_accepted`、`package`、`["photos"]`，帶 `job_id` 與 `package_id`；打包服務是 `not_accepted`、`photos`、`["package"]`，帶 `job_id`。
  - 第三次呼叫：Lambda 接受這個內容時，同樣要回 `null`、沒有 `FunctionError`，照片函式的日誌群組查到一行 `not_accepted`、`thumbnail`、`["photos"]` 的紀錄，原始文字裡的 `job_id` 是 `\ud800` 跳脫。Lambda 拒收（例如 `InvalidRequestContentException`）時，記下錯誤代碼與訊息，代表這種事件送不進函式。
  - 在本任務下記錄呼叫時間、查到的紀錄與每行的長度（位元組）。長度用來確認 design 對日誌量的估計。
  - 演練紀錄（2026-12-11，擁有者同意；台北時間；AWS 操作都用 `naver-test-deployer`）：
    1. 以 Deploy Test 部署 `fix/log-ignored-worker-events`（commit `59f5d77`，run 48753588038）：17:23:14 觸發，建置 17:25:43 完成，部署 17:30:29 完成，結論 `success`。兩支測試函式換到同一個新映像（`test-python-photo-parser@sha256:43b89f5a…`），`LastUpdateStatus` 都是 `Successful`。
    2. 以 `RequestResponse` 直接呼叫（時間是 CLI 送出請求的時間）：
       - 17:31:34 照片函式收 `package` 事件：`StatusCode` 200，回 `null`，沒有 `FunctionError`。
       - 17:31:38 打包服務收 `photos` 事件：`StatusCode` 200，回 `null`，沒有 `FunctionError`。
       - 17:31:40 照片函式收 `job_id` 是 `\ud800` 的事件：Lambda 接受這個內容，`StatusCode` 200，回 `null`，沒有 `FunctionError`。
    3. Logs Insights 以 `filter event = "worker_event_ignored"` 查兩個日誌群組（17:30 起），查到 3 行，一次呼叫剛好一行，欄位都與 spec 規則相符：
       - 17:31:38.670 照片函式，172 位元組：`{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "package", "accepted_types": ["photos"], "job_id": "rehearsal-job", "package_id": "rehearsal-p1"}`
       - 17:31:40.384 打包服務，142 位元組：`{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "rehearsal-job"}`（事件的 `blog_url` 沒有寫進紀錄）
       - 17:31:40.900 照片函式，137 位元組：`{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "\ud800"}`。原始文字裡是 `\ud800` 跳脫，解析後是原本的代理字元。
    4. 每行長度（不含結尾換行）實測 137–172 位元組，比 design 估計的 150–250 位元組略短；一次忽略只多一行這個長度，日誌量不必另外處理。
    5. `naver-test-deployer` 可以直接呼叫兩支測試函式，也可以用 Logs Insights（`logs:StartQuery`）查詢這兩個測試日誌群組。
- [x] 2.2 [after: 2.1] 擁有者合併後，確認正式環境已部署 2.1.3。
  - 驗證：Backend CD 的 `deploy` job 成功，`backend-v2.1.3` 的 tag 與 GitHub Release 存在。正式的照片函式與打包服務函式都更新成這次的映像：讀取函式設定要用哪個 AWS profile，先經擁有者同意。
  - 正式環境不另外送事件測試。在本任務下記錄部署完成時間。
  - 部署紀錄（2026-12-11，台北時間；讀取函式設定經擁有者同意以 `naver-root` 唯讀查詢）：
    1. PR #108 於 17:46:14 合併（merge commit `46ca181`）。
    2. Backend CD（run 48757370182）結論 `success`：建置 17:47:10–17:48:34，`deploy` job 17:48:39–17:53:13（**部署完成時間 17:53:13**），Release Notes 與 GitHub Release 17:53:17–17:54:13。
    3. `backend-v2.1.3` 的 tag 指向 `46ca181`，GitHub Release「Backend v2.1.3」於 17:54:10 發布。
    4. 這次的映像 `naver-blog-image-downloader-lambda@sha256:363e5d10…`（ECR 標籤 `2.1.3-46ca18183a0d`）於 17:50:54 推送。正式打包服務函式 `prod-photo-resources-python-packager`（17:51:15 更新）與正式照片函式 `naver-blog-image-downloader`（17:52:01 更新）都換成這個映像，`LastUpdateStatus` 都是 `Successful`、`State` 都是 `Active`。
