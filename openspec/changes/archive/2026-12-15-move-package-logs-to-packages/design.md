## Context

打包服務（#65 拆出的 `<stack 名稱>-python-packager` 函式，程式在 `apps/backend/src/packager/`）每次執行打包 worker，都會在 `handle_package_worker` 的 `finally` 呼叫 `repository.save_package_log`，把這次收集到的 debug log 寫進 S3。位置由 `storage/keys.py` 的 `package_log_key` 決定，目前是 `jobs/{package_id}/{package_id}_logs.json`。

查證過的現況（2026-12-15）：

- **存放位置的定義**：Python 的存放位置只在 `apps/backend/src/storage/keys.py` 定義（#61 決定，由 `tests/test_architecture_boundaries.py` 看守：`jobs/`、`packages/` 開頭的字串常數只能出現在這個檔案）。`package_log_key` 的 docstring 已註明位置放錯、由 #72 處理。
- **到期規則**（`infra/platform/photo-storage.yaml`，Platform CD 部署的 photo-storage stack）：兩個環境都有 `expire-jobs`（`jobs/`，1 天）與 `expire-packages`（`packages/`，1 天，#73 的 prod-photo-bucket-retention 決定「packages/ 在兩個環境都 1 天到期」）。log 換前綴後，保留時間仍是 1 天。
- **IAM**（`infra/photo-resources.yaml`，Backend CD 部署的 photo-resources stack）：
  - 打包服務角色 `PackagerRole` 的內嵌政策有 `S3JobStorage`（`jobs/*` 的 GetObject、PutObject）與 `S3PackageStorage`（`packages/*` 的 GetObject、PutObject），兩個環境都有；測試環境另有 `packages/*` 的 AbortMultipartUpload。
  - 照片函式沒有 `packages/*` 權限；AI 解析（`infra/ai-parser.yaml`）只有 `jobs/*`。兩者都不碰打包 log。
- **Go 後端**：`apps/backend-go/job_store.go` 只讀寫 `jobs/{job_id}/{job_id}_results.json`，不碰打包 log。
- **契約測試**：`infra/contract/shared/photo_resources_test.go`、`aiparser/ai_parser_test.go`、`platform/photo_storage_test.go` 檢查的是權限與到期規則的前綴，沒有檢查打包 log 的位置。上面兩項都不需要改，所以這些測試不受影響。
- **讀打包 log 的地方**：只有後端測試（`test_packaging_flow.py`、`test_invocation_log_scope.py` 各有一個寫死舊位置的輔助函式）與人工在 S3 主控台查看。Web 與 Go 都不讀。
- **寫入失敗時**：`save_package_log` 的例外會從 `finally` 往外拋。這時打包狀態已經寫好，Lambda 的非同步重試（預設最多 2 次）會再執行一次整個打包。`handle_package_worker` 開始時不檢查打包狀態，所以會重新下載、打包、上傳。

## Goals / Non-Goals

**Goals:**

- 打包的所有物件（結果文件、ZIP、快取索引、log）都在 `packages/` 底下，打包 worker 不再寫 `jobs/{package_id}/`。
- 打包 log 的欄位名稱和內容一致：`{"package_id": ..., "logs": [...]}`。
- 保存打包 log 失敗時，打包結果不受影響，Lambda 不重試，而且有不受 `DEBUG_MODE` 影響、可以用 CloudWatch Logs Insights 查到的紀錄。

**Non-Goals:**

- 不收回打包服務角色對 `jobs/*` 的任何權限，理由見「jobs/* 的寫入權限留給 #66 收回」。
- 不搬移已經寫在 `jobs/{package_id}/` 的舊 log：它們由 `expire-jobs` 在 1 天後自然刪除。
- 不改到期規則與任何 IAM 權限：`packages/` 已有 1 天到期，打包服務角色也已能寫 `packages/*`。`infra/photo-resources.yaml` 只改一處註解。
- 不改擷取 log（`jobs/{job_id}/{job_id}_logs.json`）的位置與欄位：它屬於任務，放在 `jobs/` 是對的。
- 不併入 #71（打包時邊下載邊寫入 ZIP）與 #66（拆出任務服務）。三者都動到打包服務：
  - #71 改 `packager/archive.py`、`packager/fetcher.py`、`packager/worker.py` 的下載與寫 ZIP 流程；
  - #66 改 `packager/worker.py` 與 `packager/service.py` 取任務的方式，以及 `infra/photo-resources.yaml` 的打包服務角色；
  - 這次只改 `packager/worker.py` 的 `finally` 與 `packager/repository.py` 的 `save_package_log`，和 #71、#66 的重疊只有 `packager/worker.py`。
- 不在打包 worker 開始時加上「打包已結束就略過」的檢查。這能讓 Lambda 重試變得無害，但改的是重試的整體行為，超出這次範圍；這次只讓保存 log 不再觸發重試。

## Decisions

### 打包 log 改存到 packages/{package_id}/{package_id}_logs.json

`storage/keys.py` 的 `package_log_key` 改回傳 `packages/{package_id}/{package_id}_logs.json`，和打包結果文件放在同一個資料夾，命名方式和擷取 log（`jobs/{job_id}/{job_id}_logs.json`）對稱。

- 理由：打包的資料歸打包服務擁有（「後端與 CI/CD 對齊計畫」的依資料歸屬拆服務），`jobs/` 之後只歸任務服務讀寫。Python 只有這一處定義，改一處即可。
- 替代方案：放在 `packages/logs/{package_id}.json`。不採用：和結果文件分在兩個資料夾，查一次打包要看兩個地方；也和擷取 log 的命名不對稱。

### 打包 log 的欄位改叫 package_id

log 文件從 `{"job_id": <package_id>, "logs": [...]}` 改成 `{"package_id": <package_id>, "logs": [...]}`。

- 理由：`job_id` 裝的是打包 ID，容易讓讀的人誤以為是任務 ID。`packager/repository.py` 的註解已寫明欄位名稱留給 #72 一併處理。新位置沒有既有的讀取者，正是改名的時機。
- 替代方案：保留 `job_id`，讓兩種 log 文件形狀相同。不採用：兩種 log 已經放在不同前綴、由不同服務寫入，沒有共用讀取程式需要同一個欄位名稱。

### 保存打包 log 失敗時只記錄、不讓 worker 失敗

`handle_package_worker` 的 `finally` 以 `try`／`except Exception` 包住 `save_package_log`。失敗時以 `helper.log_event` 印一行 `{"event": "package_log_not_saved", "package_id": <package_id>, "error_type": <例外類別名稱>}`，worker 照常返回。

- 理由：
  - 打包 log 只是除錯資料，打包結果早已寫進打包文件。讓 log 的寫入失敗觸發 Lambda 重試，會重新下載、打包、上傳整份 ZIP，使用者看不到任何好處。
  - 不記錄又會把權限錯誤藏起來。`log_event` 不受 `DEBUG_MODE` 影響、是純 JSON，可以在打包服務的日誌群組以 `event = "package_log_not_saved"` 查到。這和 `worker_event_ignored`、`image_host_blocked` 的做法相同。
- 只記例外類別名稱（例如 `ClientError`），不記例外訊息：S3 的錯誤訊息可能帶 bucket 與 key，紀錄保持最少欄位；要細查時再看同一次呼叫的其他紀錄。
- `packager` 不能匯入 `botocore`（邊界規則：只有 `storage/s3.py` 可以），所以攔截 `Exception`，不攔特定的 S3 例外類別。
- 替代方案：照舊讓例外往外拋，靠 Lambda 重試補寫 log。不採用：重試會重做整個打包，而且 worker 開始時不檢查打包狀態，已完成的打包可能被重跑一遍。

### jobs/* 的寫入權限留給 #66 收回

這次不收回打包服務角色對 `jobs/*` 的 `s3:PutObject`。

- 理由：
  - 搬走 log 之後，打包服務仍會寫 `jobs/`：`jobs.service.get_packageable` 讀到逾期的處理中任務時，以 ETag 條件寫入把任務改成 `failed`（逾期收斂）。這段程式在打包服務函式裡執行，收回權限會讓逾期任務的打包請求失敗。
  - split-packaging-service 的決定「打包服務暫時讀寫 jobs/」寫明：#66 改成呼叫任務服務的 `get_packageable` 時收回。
- 結果：#72 合併後，#66 範圍裡「`s3:PutObject` 要等 #72」的前提就滿足了。#66 把逾期收斂移到任務服務之後，就能一次收回 `jobs/*` 的讀寫。
- 替代方案：這次只收回 `jobs/*` 的 PutObject、保留 GetObject。不採用：會讓逾期收斂的條件寫入以 `AccessDenied` 失敗，打包入口回 500。

### 不改基礎設施，單一 PR 由 Backend CD 部署

打包服務角色已能寫 `packages/*`，所以程式改了就能部署，不必先發 IAM。這次只 bump 後端版號（`apps/backend/pyproject.toml` 2.2.0 → 2.2.1，patch：不影響正式使用者看到的行為），在 `apps/backend` 執行 `uv version --bump patch`，同時更新 `uv.lock`。

- `infra/photo-resources.yaml` 只改註解。它屬於 Backend CD 的部署內容，改了也要 bump，和程式在同一個 PR 一起 bump。
- 不涉及 `infra/platform/` 的模板，不必 bump 平台版號。

## Implementation Contract

**行為**

- 打包 worker 結束時（完成或失敗），log 寫到 `packages/{package_id}/{package_id}_logs.json`，內容是 `{"package_id": <package_id>, "logs": [<紀錄>...]}`。`jobs/{package_id}/` 底下不會出現任何物件。
- 打包文件不存在時（`gone-package` 情境），worker 仍不建立打包文件，log 寫在 `packages/gone-package/gone-package_logs.json`。
- 保存 log 時拋出任何 `Exception`：
  - 標準輸出有剛好一行 JSON：`{"event": "package_log_not_saved", "package_id": "<id>", "error_type": "<例外類別名稱>"}`，沒有其他欄位，不受 `DEBUG_MODE` 影響；
  - worker 正常返回、不拋出，打包文件維持 worker 已寫入的狀態。

**介面與資料形狀**

- `storage.keys.package_log_key(package_id) -> str` 回傳 `packages/{package_id}/{package_id}_logs.json`，docstring 去掉「放錯位置、由 #72 處理」的說明。
- `packager.repository.save_package_log(package_id, logs)` 寫入 `{"package_id": package_id, "logs": logs}`，docstring 去掉「照現況保留」的說明。
- 新的事件名稱 `package_log_not_saved`，以 `helper.log_event` 印出。它也會收進 log list，但這時 log 已經寫不進 S3，只會出現在標準輸出。

**驗收**

- `apps/backend/tests/test_packaging_flow.py`：
  - 打包完成、打包失敗（所有圖片下載失敗）、打包文件不存在三種情況，log 都在 `packages/` 新位置、欄位是 `package_id`、`jobs/{package_id}/` 底下沒有物件；
  - 新增 log 寫入失敗的測試：替身 S3 對 log 的 key 拋錯 → 打包是 `completed`、ZIP 存在、worker 沒有拋出、標準輸出剛好一行 `package_log_not_saved` 且欄位只有三個。
- `apps/backend/tests/test_invocation_log_scope.py`：打包 log 的輔助函式與文件形狀檢查改成新位置與 `package_id`，擷取 log 的檢查不變。
- `apps/backend/tests/test_ai_image_download.py`：寫死舊位置的常數改成新位置。
- 先改測試、確認新測試在舊程式上失敗，再改程式。
- devcontainer 內 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`、`uv run --no-sync ruff check .`、`uv run --no-sync ruff format --check .` 通過。

**範圍**

- 範圍內：`storage/keys.py` 的 `package_log_key`、`packager/repository.py` 的 `save_package_log`、`packager/worker.py` 的 `finally`、上述三個測試檔、`apps/backend/CLAUDE.md` 的存放位置表與打包段落、`infra/photo-resources.yaml` 的打包服務角色註解、後端版號。
- 範圍外：IAM 權限、到期規則、擷取 log、Go 後端、打包 worker 的重試略過、#71、#66。

## Risks / Trade-offs

- [部署當下還在執行的打包 worker 用舊程式，log 會寫到舊位置] → 不影響打包結果；舊位置的 log 由 `expire-jobs` 在 1 天後刪除。只有在部署當下查 log 的人要兩個位置都看。
- [攔截所有例外可能把非權限的程式錯誤也藏起來] → 攔截範圍只有 `save_package_log` 這一個呼叫，它只做組文件與寫 S3。紀錄帶 `error_type`，在打包服務的日誌群組以 `event = "package_log_not_saved"` 就查得到。
- [Lambda 重試在其他失敗情況仍會重做整個打包] → 這次沒有處理（見 Non-Goals）。只要不是 log 寫入失敗，行為和現在相同。

## Migration Plan

1. 一個 PR：測試 → 程式 → 文件與模板註解 → `uv version --bump patch`。合併後 Backend CD 部署 `backend-v2.2.1`，只更新 `prod-photo-resources` stack，IAM 不變。
2. 部署後在正式環境打包一次（以 Web 下載任一篇文章的照片），確認：
   - `packages/{package_id}/{package_id}_logs.json` 出現、欄位是 `package_id`；
   - `jobs/{package_id}/` 沒有新物件；
   - 打包服務的日誌群組沒有 `package_log_not_saved`。
3. 回復：revert 這個 PR 並再 bump 一次 patch，log 回到舊位置。新位置留下的 log 由 `expire-packages` 在 1 天後刪除。
