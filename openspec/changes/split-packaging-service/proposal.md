## Summary

把打包（`package`、`package_status` 兩個 action 與打包 worker）從現在的 Python 函式拆到新的打包服務函式。打包服務沿用同一個 Python 映像，只換成不載入 Playwright 的入口；原本的 Python 函式仍是 `POST /api/photos` 的入口，收到打包請求時以 Lambda 直接呼叫轉給打包服務。打包規則不變；對外的 API 回應也不變，只有兩個例外：識別碼不是字串時改回 400，打包服務被節流時回 503（#65）。

## Motivation

- 打包和 Playwright 擷取擠在同一支函式：共用 512 MB 的 `/tmp`、同一個 IAM 角色與同一份並行名額。#64 的測試環境演練中，同一個執行環境跑過 3 次擷取後 `/tmp` 被佔滿，之後的打包都以 `No space left on device` 失敗（#97）。
- 後端的目標架構是依資料歸屬拆成服務（#76）：打包服務擁有 `packages/`，任務服務擁有 `jobs/`。打包是兩種任務共用的下游，最獨立、好處最直接，所以先拆。
- 時機已到：#61 已把打包程式整理到 `packager/`，#64 已把兩種任務的打包規則統一成一套，搬移時不必再分兩套行為。

## Proposed Solution

- **新的打包服務函式**：photo-resources 模板在兩個環境各新增一支函式（名稱由 stack 名稱衍生，例如 `prod-photo-resources-python-packager`），映像參數仍是 `PythonImageUri`，以 `ImageConfig.Command` 指定打包服務的入口。它有自己的角色（內嵌政策）、日誌群組，並匯出 `<環境>-PackagerFunctionArn`，給之後的路由切換（#67）使用。記憶體、逾時與 `/tmp` 大小維持和現在相同。
- **內部 API**：打包服務接受 `{"op": "request_package", ...}` 與 `{"op": "get_package", ...}` 兩種同步呼叫，回傳成功結果或固定的錯誤代號；只有原函式的 HTTP 入口把代號轉成 HTTP 狀態碼，回應內容與現在相同。打包 worker 改由打包服務以非同步方式呼叫自己。
- **任務資料暫時照舊**：任務服務（#66）拆出前，打包服務照舊自己讀任務、收斂逾期的 AI 任務、把打包 log 寫在 `jobs/{package_id}/` 底下，所以角色暫時也開 `jobs/` 的讀寫；#66 改成呼叫任務服務時收回。
- **分三個 PR**：
  1. 帳戶基礎 stack 允許正式環境建立 `prod-photo-resources-` 開頭的新資源，photo-resources 模板加入打包服務。這個 PR 不升後端版號，Backend CD 只會略過；合併前由擁有者在本機以分支上的模板部署帳戶基礎 stack。
  2. 打包服務的程式與原函式的轉呼叫，後端 2.1.0 → 2.1.1。先以 Deploy Test 演練，合併後由 Backend CD 一起部署模板與程式。
  3. 原函式交出 `packages/` 的權限、打包 worker 與 `IMAGE_HOSTS`，後端 2.1.1 → 2.1.2。之後打包服務是 `packages/` 唯一的讀寫者。
- **拆分前的確認**：先看 CloudWatch 的 `ConcurrentExecutions` 與 `Throttles`，確認帳戶並行上限 10 仍然夠用。

## Alternatives Considered

- **照計畫新增不含 Playwright 的精簡映像**：共用部署 workflow 刻意只支援一個映像（契約測試逐字固定），Backend CD、Deploy Test 與 CI 都要改成兩個映像，帳戶基礎 stack 還要新增兩個 ECR repository，但模板離 51,200 位元組的上限只剩 262 位元組。這次的目標是把打包移到自己的函式，用同一個映像換入口就達得到；精簡映像延到 #66 任務服務也需要時再評估。
- **由原函式把照片網址傳給打包服務、角色只開 `packages/`**：worker 不能再重讀任務，spec 要改；打包 log 也得先搬到 `packages/`（#72）；#66 時接法還要再改一次。不採用，改為暫時開 `jobs/`，打包行為完全不變。
- **新增打包服務的同一次部署就收回原函式的權限**：部署當下正在進行的打包，或已排入佇列的打包 worker 事件，會因為原函式沒有權限或沒有 worker 而失敗或停在 `processing`。不採用，改成分開的第三個 PR。

## Impact

- Affected specs: `backend-image-packaging`、`infrastructure-environments`、`backend-photo-extraction`
- Affected code:
  - Modified:
    - infra/account-bootstrap.yaml
    - infra/photo-resources.yaml
    - infra/contract/account/account_bootstrap_test.go
    - infra/contract/shared/photo_resources_test.go
    - apps/backend/src/app.py
    - apps/backend/src/workers.py
    - apps/backend/src/routes/photos.py
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/flow_wiring.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/tests/test_ai_packaging.py
    - apps/backend/tests/test_architecture_boundaries.py
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - infra/README.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
  - New:
    - apps/backend/src/packager_app.py
    - apps/backend/src/packager/api.py
    - apps/backend/src/packager/client.py
    - apps/backend/tests/test_packager_service.py
    - apps/backend/tests/test_workers.py
  - Removed: 無
