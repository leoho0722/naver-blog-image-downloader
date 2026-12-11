## Problem

Lambda 函式收到背景 worker 事件（含 `_async_worker` 的事件）時，`workers.dispatch` 只執行這個入口負責的類型，其他一律忽略。忽略時什麼紀錄都沒有，日誌群組裡看不出曾經收到、也略過了一個事件。

會遇到的情況：

- 服務拆分的過渡期：打包服務拆分（#65）的第三個 PR 讓照片函式不再執行打包 worker。部署前已排進 Lambda 非同步佇列、送到照片函式的打包事件，部署後才送達的話會被忽略，那筆打包就一直停在 `processing`；照片函式的日誌群組卻什麼都看不到。這次靠檢查 S3 的打包文件才確認沒有打包卡住（見 `openspec/changes/archive/2026-12-11-split-packaging-service/tasks.md` 的 4.4）。之後拆任務服務（#66）與路由切換（#69）都會再遇到類似的過渡期。
- 設定漏掉：新增 worker 時忘了在入口匯入模組，或忘了把類型加進入口的 `WORKER_TYPES`，事件一樣被靜默略過（`apps/backend/CLAUDE.md` 的「新增路由方式」已提醒這一點）。

重現方式：對照片函式直接送 `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}`，函式正常結束。正式環境開著 `DEBUG_MODE`，照片函式會先以 `helper.debug_print` 印出一行 `[DEBUG] Event: ...` 的純文字，但看不出這個事件被略過；測試環境沒有 `DEBUG_MODE`，連這行都沒有。打包服務的入口不印收到的事件，兩個環境都只剩 Lambda 平台自己的 START／END／REPORT 紀錄。

## Root Cause

`apps/backend/src/workers.py` 的 `dispatch` 在三種情況直接 `return`：`_worker_type` 不是字串、類型不在入口負責的集合裡、類型在集合裡但沒有任何 worker 註冊它。這三種情況都沒有寫任何紀錄。當初的規格只要求忽略時「不寫 S3、不呼叫函式、不拋錯」（`openspec/specs/backend-image-packaging/spec.md` 的 Requirement「Async worker dispatch supports package type」），沒有要求留下紀錄。

## Proposed Solution

`workers.dispatch` 在這三種忽略的情況，以既有的 `helper.log_event` 印出一行 JSON：`event` 是 `worker_event_ignored`，並帶上忽略的原因、事件的 worker 類型、這個入口負責的類型，以及事件裡的 `job_id`、`package_id`（有帶而且是字串時）。`helper.log_event` 不受 `DEBUG_MODE` 影響，印出的是純 JSON，可以用 CloudWatch Logs Insights 以 `event = "worker_event_ignored"` 篩選；兩支函式各自寫在自己的日誌群組，看日誌群組就知道是哪個入口忽略的。

修在 `dispatch` 這個共用的分派點，兩個入口（`app.lambda_handler` 與 `packager_app.lambda_handler`）不必各自加紀錄，日後新增的入口也自動有。忽略的行為本身不變：仍然不寫 S3、不呼叫函式、不拋錯，回傳 `None`。

這是根本修正：問題是「忽略時沒有紀錄」，修正後每次忽略都會留下紀錄。

實作時另外發現：事件的識別碼若含 UTF-8 無法編碼的字元（落單的代理字元，例如事件 JSON 裡的 `"\ud800"`），`helper.log_event` 印出時會拋出 `UnicodeEncodeError`，讓 `dispatch` 拋錯而不是安靜忽略（2026-12-11 在 devcontainer 實測，標準輸出是管線、編碼 UTF-8）。原因在共用的 `helper.log_event`：`json.dumps(..., ensure_ascii=False)` 會把這種字元原樣留下，寫到標準輸出時才編碼失敗。所以一併修正 `helper.log_event`：印出時把 UTF-8 無法編碼的字元寫成 JSON 的 `\uXXXX` 跳脫，整行仍是合法 JSON，中文等其他字元照舊不跳脫。被擋圖片主機的紀錄（`image_host_blocked`）也用同一個函式，一起受益。

## Success Criteria

- `apps/backend/tests/test_workers.py`：三種忽略情況各印出一行 `worker_event_ignored` 紀錄，欄位與 spec 的範例一致；`DEBUG_MODE` 沒設定時照樣印出；執行 worker 時不印這行紀錄；`worker_types` 誤傳成字串時照舊拋出 `TypeError`，不印紀錄。
- `apps/backend/tests/test_packager_service.py` 與 `apps/backend/tests/test_package_forwarding.py`：spec 範例表「Ignored worker events」的每一列，入口都印出一行對應的紀錄，而且照舊沒有 S3 呼叫、沒有函式呼叫、已保存的文件沒有改動。
- `apps/backend/tests/test_helper_log_event.py` 與 `apps/backend/tests/test_workers.py`：標準輸出以嚴格的 UTF-8 編碼時，識別碼含落單代理字元的事件照樣被忽略、不拋錯，印出的那一行解析後等於原本的欄位。
- devcontainer 內的後端 `unittest`、`ruff check` 與 `ruff format --check` 都通過。
- 以 Deploy Test 部署分支後，對測試環境的兩支函式各送一個它不負責的 worker 事件，兩個日誌群組都查得到一行 `worker_event_ignored` 紀錄，欄位與事件相符。

## Impact

- Affected specs: `backend-image-packaging`
- Affected code:
  - Modified:
    - apps/backend/src/workers.py
    - apps/backend/src/helper.py
    - apps/backend/src/app.py
    - apps/backend/src/packager_app.py
    - apps/backend/tests/test_workers.py
    - apps/backend/tests/test_helper_log_event.py
    - apps/backend/tests/test_packager_service.py
    - apps/backend/tests/test_package_forwarding.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - infra/README.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
  - New: none
  - Removed: none
- 版號：後端 patch（2.1.2 → 2.1.3）。只多了日誌紀錄，對使用者可見的行為不變。
