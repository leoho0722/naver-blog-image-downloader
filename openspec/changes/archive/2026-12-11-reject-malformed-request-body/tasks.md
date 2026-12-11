> 變更紀錄（2026-12-11，ingest）：
> - 這個 change 由 `reject-unencodable-request-text` 改名，範圍擴大到 #106 與「請求內容不是合法 JSON 物件」。
> - 原本的 1.1、1.2 尚未開始，已由下面的 1.1–1.4 取代：測試的事件組法、實作前結果與檔名都已更新。
> - 原本的 2.1、2.2、3.1、4.1 尚未開始，改寫成下面同編號的任務。
>
> 變更紀錄（2026-12-11，ingest，依 verify／review 結果與擁有者決定）：
> - spec「Treat an empty body as an empty object」改成三種事件的範例表「empty bodies」：body 是空字串、事件沒有 `body` 欄位、`body` 欄位的值是 JSON null。需求本文同時寫明 JSON null 的 `body` 欄位和 body 文字 `null` 不同，後者解析後不是物件，回 400。程式行為不變。
> - 新增 1.5：補範例層級的情境註記、兩種空 body 的測試，以及第一個測試改用共用斷言。只改測試檔。
> - 3.1 維持勾選，紀錄的是 1.5 之前的結果。新增 3.2，在 1.5 完成後重跑同樣三個指令；4.1 改成也要等 3.2。

## 1. 入口先查路由，再嚴格解析請求內容

- [x] 1.1 新增 `apps/backend/tests/test_malformed_request_body.py`，先寫格式類的測試，對應 spec 需求「The photo function rejects malformed request bodies」的三個情境：
  - **涵蓋的情境**：
    - `backend-api-routes / Reject a body that is not a standard JSON object`：以 `subTest` 跑範例表的 12 種 body 文字。
    - `backend-api-routes / Treat an empty body as an empty object`。
    - `backend-api-routes / Return 404 for an unknown path without parsing the body`。
  - **事件組法**：
    - 不要用 `Backend.request`。
    - 先以 `flow_fakes.api_request({}, path=...)` 組出事件，再把 `event["body"]` 換成表中的原始字串；base64 案例另外設 `event["isBase64Encoded"] = True`。
    - 以 `backend.handle_event(event)` 送入。
  - **斷言**：
    - 狀態碼與 `error` 文字（400 是 `請求內容格式錯誤，請檢查輸入後再試一次。`）。
    - 400 的案例另外斷言 `backend.s3.calls`、`backend.lambda_client.invocations`、`backend.lambda_client.sync_invocations`、`backend.aws.requested_services` 都是空清單。
  - **寫法**：每個測試方法上方加 `# spectra-scenario: backend-api-routes / <情境名稱>`；每個常數各自寫正體中文註解。不修改 `tests/flow_fakes.py` 與 `tests/flow_wiring.py`。
  - **驗證**：在 devcontainer 的 `apps/backend`，先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`，再執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests -p test_malformed_request_body.py`。實作前的結果應和 2026-12-11 以現有替身實測的一樣：
    - `{`、`[]`、`"abc"`、`1`、`null`、10000 層、base64：例外直接穿出 `lambda_handler`（`JSONDecodeError`、`AttributeError`、`RecursionError`），測試報錯。
    - `indices` 含 `NaN`、`Infinity`、`-Infinity`、`1e400`：回 400，但訊息是「照片選擇格式錯誤，請重新選擇照片後再試一次。」，且有 1 次同步呼叫。替身接受非標準 JSON 的事件，正式環境不會。
    - `blog_url` 是 `NaN`：回 202，有 S3 寫入與 `Event` 呼叫。
    - 未知路徑加上 `{`：`JSONDecodeError`。
    - 空 body：已經回 400「缺少 blog_url 參數」，實作前就通過。
- [x] 1.2 [after: 1.1] 在 `apps/backend/src/router.py` 與 `apps/backend/src/app.py` 落實格式類的檢查，讓 1.1 的測試全部通過，並讓修改後的需求「Python accepts regular extraction jobs asynchronously」成立：
  - 依「先查路由，找到才解析與檢查請求內容」：
    - 新增 `router.find_handler(path, method)`，移除 `router.dispatch`。
    - `lambda_handler` 改成：背景 worker 事件 → `OPTIONS` → 查路由，找不到回 404 → 解析請求內容 → 呼叫 handler。
  - 依「以嚴格模式解析請求內容」：
    - 以 `json.loads` 的 `parse_constant`、`parse_float` 掛勾拒絕 `NaN`、`Infinity`、`-Infinity` 與非有限數。
    - 攔下 `ValueError` 與 `RecursionError`；解析結果不是物件時算不合法。
    - 沒有 `body`、`None`、空字串時當成 `{}`。
  - 依「不解碼 base64 請求內容」，`isBase64Encoded` 不做特別處理。
  - 依「所有格式問題回同一個 400 固定訊息，不帶回原值」，以常數 `_MALFORMED_BODY_MESSAGE` 回 `build_response(400, ...)`。
  - 新函式、掛勾與常數都有正體中文 docstring 或註解。
  - 修改後的需求「Python accepts regular extraction jobs asynchronously」指的是：請求內容不合法時，不會走到提交、缺少 `blog_url` 與 `未知的 action` 的規則；請求內容合法時，`tests/test_extraction_flow.py` 等既有測試的斷言都不用改。
  - **驗證**：1.1 的測試全部通過；`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 沒有失敗；在 `apps/backend` 執行 `git diff --stat -- src`，只列出 `src/app.py` 與 `src/router.py`。
- [x] 1.3 [after: 1.2] 在同一個測試檔補上落單代理字元的測試，對應 spec 需求「The photo function rejects malformed request bodies」的另外三個情境：
  - **涵蓋的情境**：
    - `backend-api-routes / Reject a lone surrogate in each photos action`：以 `subTest` 跑範例表的五種請求。
    - `backend-api-routes / Reject a lone surrogate outside the fields the action uses`：物件的鍵、`indices` 陣列元素、3000 層巢狀陣列；3000 層的案例直接組出 body 字串，不經 `json.dumps`，而且不能拋出 `RecursionError`。
    - `backend-api-routes / Accept text with a valid surrogate pair`。
  - **事件組法**：
    - body 以 `json.dumps(body)`（`ensure_ascii=True`）組出，產生和 API Gateway 交給函式相同的 `\ud800` 跳脫文字；其餘同 1.1。
    - 😀 的案例，Python 的值直接寫實際的 emoji 字元，由 `json.dumps` 產生 `\ud83d\ude00` 跳脫對。不要在 Python 字面值裡寫兩個 `\u` 代理字元：那是兩個落單代理字元，不是 😀。
  - **斷言**：
    - 400 的案例：`error` 是 `請求內容格式錯誤，請檢查輸入後再試一次。`，回應本文能以 UTF-8 嚴格編碼，而且四個替身紀錄都是空清單。
    - 😀 的案例：回 202，存進任務文件的 `blog_url` 等於 `https://blog.naver.com/user/1?q=中文한글😀`。
  - **驗證**：同 1.1 的指令。在 1.2 完成、1.4 尚未實作時，結果應和現有替身實測的一樣：
    - `action` 含落單代理字元：回 400，但訊息是 `未知的 action: …`，帶回原值。
    - `blog_url`：`UnicodeEncodeError` 穿出。
    - `status` 的 `job_id`：404「任務不存在」。
    - `package` 的 `job_id`：404「任務不存在」，有 1 次同步呼叫。
    - `package_status`：404「打包任務不存在」。
    - 物件的鍵、`indices`、3000 層：都回 202，有 S3 寫入與 `Event` 呼叫。
    - 😀：回 202，已經通過。
    - 替身不會像 botocore 一樣嚴格編碼 S3 key，所以這裡是 404，不是 500。不要為了重現 500 去改替身。
- [x] 1.4 [after: 1.3] 在 `apps/backend/src/app.py` 加上無法編碼字串的檢查，讓 1.3 的測試全部通過，並讓修改後的需求「Photo function forwards package actions to the packaging service」成立：
  - 依「檢查整份請求內容，包括物件的鍵與用不到的欄位」，檢查物件的值、鍵與陣列元素。
  - 依「以迴圈走訪請求內容，不用遞迴」，新增 `_contains_unencodable_text`，以待檢查清單走訪。
  - 依「以 UTF-8 嚴格編碼判斷，成對的代理字元照常接受」，以 `str.encode("utf-8")` 判斷。
  - 不合法時回和 1.2 相同的 400。
  - 修改後的需求「Photo function forwards package actions to the packaging service」指的是：`package`、`package_status` 的請求內容不合法時，不呼叫打包服務（1.3 斷言 `sync_invocations` 是空清單）；請求內容合法時，`tests/test_package_forwarding.py` 的斷言都不用改。
  - 依「不改 S3 寫入與 HTTP 回應的序列化方式」，不動 `src/storage/s3.py`、`src/response_builder.py`、`src/helper.py`、`src/routes/photos.py`。
  - **驗證**：1.1 與 1.3 的測試全部通過；在 `apps/backend` 執行 `git diff --stat -- src`，只列出 `src/app.py` 與 `src/router.py`。
- [x] 1.5 [after: 1.4] 補強 `apps/backend/tests/test_malformed_request_body.py`，讓每張範例表都有測試對到，並涵蓋三種空 body；不改 `src/`、`tests/flow_fakes.py`、`tests/flow_wiring.py`：
  - **範例註記**：下列測試方法上方，在既有的情境註記下一行加上範例註記，格式比照 `tests/test_package_forwarding.py`（情境一行、範例一行），範例名稱逐字照抄 spec 的 `##### Example:` 標題：
    - `test_non_standard_json_object_bodies_are_rejected_with_400`：`# spectra-scenario: backend-api-routes / Reject a body that is not a standard JSON object / rejected body texts`
    - `test_lone_surrogate_in_each_photos_action_is_rejected_with_400`：`# spectra-scenario: backend-api-routes / Reject a lone surrogate in each photos action / rejected request bodies with a lone surrogate`
    - `test_lone_surrogate_outside_action_fields_is_rejected_with_400`：`# spectra-scenario: backend-api-routes / Reject a lone surrogate outside the fields the action uses / where the lone surrogate sits`
    - `test_empty_body_is_treated_as_empty_object`：`# spectra-scenario: backend-api-routes / Treat an empty body as an empty object / empty bodies`
  - **三種空 body**：`test_empty_body_is_treated_as_empty_object` 以 `subTest` 跑範例表「empty bodies」的三種事件：body 是空字串、刪掉 `body` 鍵、`body` 設成 `None`。後兩種先以 `flow_fakes.api_request({})` 組出事件再修改，以 `backend.handle_event(event)` 送入。每種事件都換一組新替身，斷言回 400、`error` 是 `缺少 blog_url 參數`、`backend.s3.written_keys()` 與 `backend.lambda_client.invocations` 都是空清單。
  - **共用斷言**：`test_non_standard_json_object_bodies_are_rejected_with_400` 的斷言改用同一個類別裡的 `_assert_malformed_body_rejection(response)`。它比原本多檢查一項：回應本文能以 UTF-8 嚴格編碼。
  - **寫法**：新增的常數各自寫正體中文註解，測試的 docstring 跟著更新。
  - **驗證**：在 devcontainer 的 `apps/backend`，先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`，再執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests -p test_malformed_request_body.py`，全部通過；在 repo 根目錄執行 `spectra coverage reject-malformed-request-body --json`，`backend-api-routes` 的六個情境與四張範例表都不再列為 `missing`；在 `apps/backend` 執行 `git diff --stat -- src tests/flow_fakes.py tests/flow_wiring.py`，只列出 `src/app.py` 與 `src/router.py`（1.2、1.4 的改動）。

## 2. 文件與版號

- [x] 2.1 [after: 1.4] 更新後端文件，讓讀者知道兩件事：照片函式先查路由，找不到回 404；找到才嚴格解析請求內容，不合法就回 400。
  - `apps/backend/CLAUDE.md`：
    - 「路由層」對 `src/app.py` 與 `src/router.py` 的說明：`router.py` 的 `dispatch()` 改成 `find_handler()`。`workers.dispatch` 不受影響，不要改。
    - 「路由分派流程」：寫明新的順序，以及哪些請求內容算不合法、錯誤訊息、不讀寫 S3、不呼叫 Lambda、背景 worker 事件不檢查。
  - `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`：「API 使用方式」（英文版是「API Usage」）加上這個 400 的共通說明，三份內容一致；英文版的錯誤訊息照中文原文寫。
  - **驗證**：內容審查，確認四份文件寫的錯誤訊息與 `app.py` 的 `_MALFORMED_BODY_MESSAGE` 一字不差，行為描述與 spec 需求一致；在 repo 根目錄執行 `grep -rn "dispatch()" apps/backend/CLAUDE.md apps/backend/README.md apps/backend/docs`，不再有指 router 的舊說法。
- [x] 2.2 落實「後端版號 patch bump 到 2.1.4」：
  - 在 devcontainer 的 `apps/backend`，先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`，再執行 `uv version --bump patch --no-sync`。
  - `pyproject.toml` 的 `project.version` 與 `uv.lock` 裡記錄的專案版號，都從 `2.1.3` 變成 `2.1.4`。
  - **驗證**：`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests -p test_build_config_versions.py` 通過；`git diff` 中這兩個檔案都只有版號這一處變動。

## 3. 完整驗證

- [x] 3.1 [after: 1.4, 2.1, 2.2] 確認整個後端在改動後仍然全部通過：在 devcontainer 的 `apps/backend`，先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`，再執行以下三個指令：
  - `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`
  - `uv run --no-sync ruff check .`
  - `uv run --no-sync ruff format --check .`
  - **驗證**：三個指令都以結束碼 0 結束，unittest 沒有失敗或錯誤。
- [x] 3.2 [after: 1.5] 1.5 改了測試檔，3.1 的結果已經不是最新的：用 3.1 的同一個環境重跑同樣三個指令（`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .`）。
  - **驗證**：三個指令都以結束碼 0 結束，unittest 沒有失敗或錯誤。

## 4. 上線後驗收

- [x] 4.1 [after: 3.1, 3.2] 合併並由 Backend CD 把後端 2.1.4 部署到正式環境後，主對話以 `curl` 對正式 API 驗收入口的新行為：
  - **部署確認**：以 `gh run list --workflow "Backend CD"` 確認包含這個 change 的那次部署是 `success`，且 `backend-v2.1.4` 的 release 已建立。
  - **網址**：以 `apps/backend/.env` 的 `API_GATEWAY_ID` 與 `AWS_REGION` 組成 `https://<API_GATEWAY_ID>.execute-api.<AWS_REGION>.amazonaws.com/default/api/photos`。這和 `tests/api.http`、正式網站用的網址相同（2026-12-11 已比對）。輸出時不印出 API ID，也不讀取 `.env` 裡的 AWS 金鑰。
  - **要擋下的請求**（`\ud800` 是 6 個 ASCII 字元的跳脫寫法，以 `--data-raw` 原樣送出）：
    - `{"action": "status", "job_id": "\ud800"}`
    - `{"action": "\ud800"}`
    - `{`
    - `{"action": "package", "job_id": "<隨機 UUID>", "indices": [NaN]}`：入口在讀任務之前就擋下，不需要真的任務。
  - **對照請求**（不碰 S3，部署前後應相同）：
    - `{"action": "download"}`
    - `{"action": "zip"}`
    - 不用「查詢不存在的任務」當對照：正式角色沒有 `s3:ListBucket`，S3 回 `AccessDenied`，依 spec 本來就回 500（2026-12-11 實測）。
  - **部署前結果**（2026-12-11 實測，詳見 proposal 的「部署前的正式環境結果」）：要擋下的前三個請求回 HTTP 500 `{"message":"Internal Server Error"}`；`{"action": "\ud800"}` 回 HTTP 400，但訊息是帶回跳脫文字的 `未知的 action: \ud800`；兩個對照請求的回應和部署後預期相同。
  - **驗證**：
    - 要擋下的四個請求都回 HTTP 400，本文能以 UTF-8 嚴格解碼、是合法 JSON，`error` 是 `請求內容格式錯誤，請檢查輸入後再試一次。`。
    - 對照請求分別回 HTTP 400「缺少 blog_url 參數」與 HTTP 400「未知的 action: zip」。
    - #113 與 #106 已經關閉。
  - **驗收紀錄**（2026-12-11，台北時間）：
    - 部署：PR #117 於 21:14:21 合併（merge commit `ab0a0db`）；Backend CD（run 48790215580）於 21:21:58 完成，`Build image`、`Deploy to production`、`Release Notes & GitHub Release` 三個 job 都是 `success`；`backend-v2.1.4` 於 21:21:53 發布，tag 指向 `ab0a0db`。
    - 21:22 以 `curl --data-raw` 對正式 API 送出（網址依上面的組法，輸出時未印出 API ID，也沒有讀取 AWS 金鑰），六個請求都符合預期：

      | 請求內容 | 回應 |
      | --- | --- |
      | `{"action": "status", "job_id": "\ud800"}` | HTTP 400 `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}` |
      | `{"action": "\ud800"}` | HTTP 400，同上 |
      | `{` | HTTP 400，同上 |
      | `{"action": "package", "job_id": "<隨機 UUID>", "indices": [NaN]}` | HTTP 400，同上 |
      | `{"action": "download"}`（對照） | HTTP 400 `{"error": "缺少 blog_url 參數"}`，和部署前相同 |
      | `{"action": "zip"}`（對照） | HTTP 400 `{"error": "未知的 action: zip"}`，和部署前相同 |

    - 六個回應的本文都能以 UTF-8 嚴格解碼，也都是合法 JSON；要擋下的四個請求部署前是三個 HTTP 500、一個帶回跳脫文字的 400。
    - #113 於 21:14:22、#106 於 21:14:23 由 PR #117 合併時自動關閉。
