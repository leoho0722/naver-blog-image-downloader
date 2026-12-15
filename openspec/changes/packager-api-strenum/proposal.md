## Why

打包服務內部 API 的操作名稱與錯誤代號，現在以字串常數分散寫在三個檔案（`apps/backend/src/packager/api.py`、`apps/backend/src/packager/client.py`、`apps/backend/src/routes/photos.py`），同一個代號各寫各的。只要一處拼錯或改漏，打包服務與照片函式就會對不上，而且只能靠流程測試抓到，型別上看不出來（#152）。

#66（change `split-job-service`）已經把任務服務的操作名稱與錯誤代號定義成 `apps/backend/src/data_models.py` 的 `StrEnum`（`JobServiceOp`、`JobServiceErrorCode`），兩個內部 API 現在寫法不一致。現在做的原因：#67 會在 `packager/api.py` 加上 HTTP 事件的處理，先做這次，兩個 change 就不會同時改同一批檔案。

命名一併統一成完整的英文單字：`data_models.py` 既有的列舉（`PhotoAction`、`JobStatus`、`PackageStatus`）都不縮寫，只有 `JobServiceOp` 用了縮寫，讀的人要先知道 `Op` 是 operation 才看得懂（擁有者 2026-12-15 決定）。

## What Changes

- `apps/backend/src/data_models.py` 新增兩個 `StrEnum`，寫法比照任務服務的列舉，值和現在的字串逐字相同：
  - `PackagerOperation`：`REQUEST_PACKAGE = "request_package"`、`GET_PACKAGE = "get_package"`。
  - `PackagerErrorCode`：`INVALID = "invalid"`、`NOT_FOUND = "not_found"`、`NOT_READY = "not_ready"`、`MALFORMED = "malformed"`、`UNAVAILABLE = "unavailable"`、`BAD_REQUEST = "bad_request"`。
- 既有的 `JobServiceOp` 改名為 `JobServiceOperation`，成員（`GET`、`GET_PACKAGEABLE`）與值不變。使用處只有 `apps/backend/src/data_models.py`、`apps/backend/src/jobs/api.py` 與 `apps/backend/src/jobs/client.py`，測試與 `openspec/specs` 都沒有用到這個名稱。
- `apps/backend/src/packager/api.py`：移除 `_OP_*` 與 `_CODE_*` 常數。
  - `handle_request` 先以 `PackagerOperation(event.get("op"))` 轉換，拋出 `ValueError` 時回 `bad_request`，再以 `match` 分派到兩個操作，和 `apps/backend/src/jobs/api.py` 的寫法相同。
  - 兩個操作需要的識別碼不同（`request_package` 是 `job_id`，`get_package` 是 `package_id`），所以識別碼仍在分派之後各自檢查。
  - `_error` 的 `code` 參數改成 `PackagerErrorCode`。
- `apps/backend/src/packager/client.py`：移除 `_OP_*` 常數，請求的 `op` 改用 `PackagerOperation`，所以多匯入 `data_models`。
- `apps/backend/src/routes/photos.py`：`_PACKAGE_ERROR_STATUS_CODES` 的鍵改成 `PackagerErrorCode` 的成員。
  - 打包服務回傳的 `code` 是 JSON 解析出來的一般字串。`StrEnum` 成員和同值的字串相等、雜湊也相同，所以以字串查表照樣命中。
- 測試：
  - `apps/backend/tests/test_packager_service.py`：無法辨識請求的補充案例加上 `op` 是布林與數字的兩列。現有案例已涵蓋 `null`、沒帶、大小寫不同、清單、物件。
  - `apps/backend/tests/test_package_forwarding.py`：新增測試，確認除了 `bad_request` 之外，每個 `PackagerErrorCode` 在 `_PACKAGE_ERROR_STATUS_CODES` 都有對應的狀態碼，而且 `bad_request` 不在表裡。之後新增代號卻忘了對應狀態碼時，這條測試會失敗。
  - 既有測試以字面字串比對 JSON，也沒有引用被移除的私有常數或 `JobServiceOp`，所以不必改斷言。
- 文件：
  - `apps/backend/CLAUDE.md` 同步更新四處：
    - `data_models` 那一行補上兩個打包列舉；
    - 打包服務一節說明操作名稱與錯誤代號來自這兩個列舉；
    - `packager/client.py` 可以匯入的模組改成 `workers`、`data_models` 與標準函式庫；
    - `JobServiceOp` 的兩處說明改成新名稱。
  - `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md` 專案結構樹中 `data_models.py` 那一行，改成新名稱並補上兩個打包列舉。
- 版號：只是重構，不影響使用者，後端 bump patch（2.2.3 → 2.2.4）。

## Non-Goals

- 不改內部 API 的 JSON 形狀、代號的值、訊息或 `retryable`；`POST /api/photos` 的回應逐字相同。操作名稱、代號，以及 `bad_request` 和 `invalid` 分開的理由，都沿用 `split-packaging-service` 的決策「打包服務的內部 API：request_package 與 get_package」，這次只換寫法。
- 內部 API 事件的 JSON 欄位維持 `"op"`，只改 Python 的型別名稱。欄位本身改名是破壞性的內部 API 變更：照片函式、打包服務與任務服務在同一次 stack 更新裡不保證同時換成新程式，要分兩次部署，這次的命名統一不值得。
- 錯誤代號列舉 `PackagerErrorCode`、`JobServiceErrorCode` 已經是完整單字，不改名。
- 已封存的 `openspec/changes/archive/2026-12-15-split-job-service/` 保留 `JobServiceOp` 的原名，當作那次 change 的歷史紀錄。
- 不比照 `jobs/api.py` 改成依錯誤代號查表取得訊息與 `retryable`。`split-job-service` 的決策「任務服務的錯誤代號」能讓一個代號只有一種訊息，但打包服務的同一個代號會有不同訊息：`not_found` 分成任務不存在與打包不存在，`not_ready` 的訊息由 `rejection_message` 依任務決定。所以 `_error` 仍由呼叫處傳入訊息與 `retryable`。
- 不新增「`packager/client.py` 只能匯入哪些模組」的看守測試：看守加強記在 #81。照片函式的匯入鏈不含 `packager.worker` 與 `packager.service` 的既有看守不變，`data_models` 只匯入標準函式庫，照片函式本來就匯入它。
- 不接 API 路由（#67），任務服務的行為也不變；`jobs/api.py`、`jobs/client.py` 只改列舉的名稱。

## Impact

- Affected specs: none
- Affected code:
  - New: (none)
  - Modified:
    - apps/backend/src/data_models.py
    - apps/backend/src/jobs/api.py
    - apps/backend/src/jobs/client.py
    - apps/backend/src/packager/api.py
    - apps/backend/src/packager/client.py
    - apps/backend/src/routes/photos.py
    - apps/backend/tests/test_packager_service.py
    - apps/backend/tests/test_package_forwarding.py
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
  - Removed: (none)
- Compatibility: no capability-level observable behavior changes。內部 API 的 JSON 逐字相同，部署當下照片函式、打包服務與任務服務短暫是不同版本時，彼此仍然互通。
