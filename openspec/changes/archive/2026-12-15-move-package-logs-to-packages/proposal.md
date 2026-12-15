## Problem

打包服務每次打包結束（不論完成或失敗）都會把這次打包的 debug log 寫進 S3，但位置是 `jobs/{package_id}/{package_id}_logs.json`，放在「任務」的前綴底下，不在「打包」的 `packages/` 底下。結果是：

- 打包的資料分散在兩個前綴：結果文件、ZIP、快取索引在 `packages/`，只有 log 在 `jobs/`。之後依資料歸屬拆服務（#66 拆出任務服務，`jobs/` 只歸任務服務讀寫）時，打包服務為了寫 log 仍要保留 `jobs/*` 的寫入權限。
- log 文件的欄位名稱叫 `job_id`，裝的卻是打包 ID，讀的人容易誤會。
- log 寫入失敗（例如權限不足）時，打包 worker 會在打包已經標成 `completed` 或 `failed` 之後以錯誤結束。Lambda 的非同步重試會再執行一次整個打包：重新下載、重新打包、重新上傳。worker 開始時不檢查打包狀態，所以重試不會略過。

## Root Cause

- 存放位置：`apps/backend/src/storage/keys.py` 的 `package_log_key` 回傳 `jobs/{package_id}/{package_id}_logs.json`。這是從舊版程式沿用下來的位置；#61 的第一層重構刻意不改任何存放位置，只把它收成 `storage/keys.py` 裡的一個定義，並註明由 #72 修正。
- 欄位名稱：`apps/backend/src/packager/repository.py` 的 `save_package_log` 照擷取 log 的形狀寫成 `{"job_id": <package_id>, "logs": [...]}`，註解寫明留給 #72 一併處理。
- 失敗處理：`apps/backend/src/packager/worker.py` 的 `handle_package_worker` 在 `finally` 呼叫 `save_package_log`，沒有攔截它的例外。

## Proposed Solution

- `package_log_key` 改回傳 `packages/{package_id}/{package_id}_logs.json`，打包的所有物件都在 `packages/` 底下。這是 Python 唯一定義打包 log 位置的地方，改一處就移除了位置放錯的根本原因。
- log 文件改成 `{"package_id": <package_id>, "logs": [...]}`。
- `handle_package_worker` 攔截保存 log 的例外：印一行不受 `DEBUG_MODE` 影響的 JSON 紀錄 `package_log_not_saved`（帶 `package_id` 與錯誤類型），worker 正常結束，打包狀態不受影響，Lambda 也不會重試。
- 不需要改基礎設施，查證結果如下：
  - 打包服務角色在兩個環境都已有 `packages/*` 的 `s3:GetObject` 與 `s3:PutObject`（`infra/photo-resources.yaml` 的 `S3PackageStorage`）。
  - `infra/platform/photo-storage.yaml` 的 `expire-packages` 規則在兩個環境都是 1 天到期，和 `expire-jobs` 的 1 天相同，log 的保留時間不變。
  - 舊位置留下的 log 由 `expire-jobs` 在 1 天後自然清掉，不搬移。
- 打包服務角色對 `jobs/*` 的 `s3:PutObject` 這次不收回：`jobs.service.get_packageable` 收斂逾期任務時仍會以條件寫入改寫 `jobs/` 的任務文件，要等 #66 改成呼叫任務服務才能收回（理由見 design）。
- 後端版號 patch：`apps/backend/pyproject.toml` 2.2.0 → 2.2.1，以 `uv version --bump patch` 更新（連同 `uv.lock`），由 Backend CD 部署；不涉及平台或儲存 stack，一個 PR 即可。

## Success Criteria

- 打包完成與打包失敗後，`packages/{package_id}/{package_id}_logs.json` 存有 `{"package_id": <package_id>, "logs": [...]}`，`jobs/{package_id}/` 底下沒有任何物件。由 `apps/backend/tests/test_packaging_flow.py` 與 `apps/backend/tests/test_invocation_log_scope.py` 的流程測試驗證。
- 保存打包 log 時 S3 拋錯，worker 照常結束、不拋出例外，打包狀態維持 `completed`（或原本的 `failed`），標準輸出有剛好一行 `{"event": "package_log_not_saved", ...}`。由新增的流程測試驗證。
- `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`ruff check`、`ruff format --check` 在 devcontainer 內通過；`spectra validate move-package-logs-to-packages` 通過。
- 合併後 Backend CD 部署 `backend-v2.2.1`；在正式環境打包一次，確認新的 log 出現在 `packages/{package_id}/`，`jobs/{package_id}/` 沒有新物件。

## Impact

- Affected specs: backend-image-packaging
- Affected code:
  - Modified:
    - apps/backend/src/storage/keys.py
    - apps/backend/src/packager/repository.py
    - apps/backend/src/packager/worker.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/tests/test_invocation_log_scope.py
    - apps/backend/tests/test_ai_image_download.py
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/CLAUDE.md
    - infra/photo-resources.yaml（只改註解：打包服務對 `jobs/` 的權限不再是為了打包紀錄）
  - New: 無
  - Removed: 無
