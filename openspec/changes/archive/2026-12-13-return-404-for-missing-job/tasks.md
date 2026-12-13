這個 change 平常放在 worktree `.spectra/worktrees/return-404-for-missing-job`（分支 `fix/return-404-for-missing-job`）。執行 `spectra` 指令時，才把 `openspec/changes/return-404-for-missing-job` 暫時移到主目錄，跑完立刻移回 worktree 再 commit。

## 1. 先改合約測試

- [x] 1.1 先改 `infra/contract/shared/photo_resources_test.go`，讓它描述需求「Packaging service owns package storage access」修改後的權限，再改模板（design「兩個角色在每個環境都加上整個 bucket 的 s3:ListBucket」）：
  - **`TestPackagerRoleS3Access`**：正式的打包服務角色與照片函式角色，「整個儲存桶」那一組（`s3BucketKey`）都是 `s3:ListBucket`，和測試環境的兩列相同。函式上方的說明改成不再寫「正式環境沒有任何儲存桶層級的權限」。
  - **`TestPackagerRoleInlinePolicy`**：兩個環境的 statement 都含 `S3BucketObjectCheck`（`s3:ListBucket`、整個 bucket 的 ARN），順序是 `WriteOwnLogs`、`S3JobStorage`、`S3PackageStorage`、（只有測試環境）`S3PackageUploadAbort`、`S3BucketObjectCheck`、`LambdaSelfInvoke`。
  - **`TestPhotoResourcesProductionPolicies`**：正式存取政策的 statement 是 `S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`；函式說明不再寫「也沒有任何 s3:ListBucket」。
  - **`TestPhotoResourcesConditionsFollowEnvironment`**：`testTrue` 清單拿掉 `AllowBucketObjectCheck`，並把它加進「已經從這份模板移除」的條件清單。
  - **情境註記**：`TestPackagerRoleS3Access` 原本的兩行註記不變；在 `TestPhotoResourcesProductionPolicies` 與 `TestPackagerRoleInlinePolicy` 上方各加一行 `// spectra-scenario: infrastructure-environments / Grant bucket listing in production without a condition`。
  - **驗證**：在 devcontainer 的 `infra/contract` 執行 `go test -race -count=1 . ./shared`。改模板之前，任務底下要記錄：上面四個測試失敗，失敗原因是正式環境少了 `S3BucketObjectCheck`／`s3:ListBucket`，或模板仍有 `AllowBucketObjectCheck`；其他測試通過。
  - 執行紀錄（2026-12-13，模板修改前，devcontainer 的 `infra/contract`）：根套件通過；`shared` 只有下列 4 個測試失敗，原因符合預期：`TestPackagerRoleS3Access`（`prod-photo-resources-PackagerRole`、`prod-photo-resources-PythonRole`）、`TestPackagerRoleInlinePolicy`（`prod-photo-resources`）、`TestPhotoResourcesProductionPolicies`、`TestPhotoResourcesConditionsFollowEnvironment`（`AllowBucketObjectCheck` 仍為 true、模板仍宣告它）。`gofmt -l .` 沒有輸出。

## 2. 實作

- [x] 2.1 [after: 1.1] 在 `infra/photo-resources.yaml` 移除條件 `AllowBucketObjectCheck`，照片函式受管政策 `PythonPolicy` 與打包服務內嵌政策的 `S3BucketObjectCheck` 改成一律加入（不再包在 `!If` 裡），寫法照測試環境現況（`Action: s3:ListBucket` 字串、`Resource` 是整個 bucket 的 ARN），兩個環境的 statement 順序符合 1.1；模板裡說明這個權限「只有測試環境」的註解改成說明「讓讀不到物件時 S3 回 `NoSuchKey`」。
  - **驗證**：1.1 的四個測試通過，`go test -race -count=1 . ./shared` 全部通過；在 devcontainer 執行 `cfn-lint infra/photo-resources.yaml` 沒有錯誤。
  - 執行紀錄（2026-12-13）：模板移除條件 `AllowBucketObjectCheck`，`PythonPolicy` 與打包服務內嵌政策的 `S3BucketObjectCheck` 改為一律加入；devcontainer 的 `cfn-lint infra/photo-resources.yaml` 沒有錯誤，`infra/contract` 的 `go vet ./...` 與 `go test -race -count=1 ./...` 6 個套件全部 ok（1.1 的 4 個測試轉為通過），`gofmt -l .` 沒有輸出。
- [x] 2.2 [after: 2.1] 照 design「寬鬆讀取的行為不變，只更新註解」更新說明，程式行為不變：
  - `apps/backend/src/storage/s3.py` 的 `read_json_lenient` docstring、`apps/backend/src/packager/repository.py` 讀快取索引的註解：寬鬆處理的理由改成「快取讀取失敗時重新打包，不讓整個請求失敗」，不再寫「正式角色沒有 `s3:ListBucket`」。
  - `apps/backend/CLAUDE.md` 的 S3 一般讀取說明：寫明兩個角色在每個環境都有 `s3:ListBucket`，讀不到物件時 S3 回 `NoSuchKey`；寬鬆讀取照舊把任何 S3 錯誤當成沒有快取。
  - `infra/README.md`：照片函式政策的說明不再寫「測試環境另有整個 bucket 的 `s3:ListBucket`」；「測試專用的 S3 權限」那一列只剩 `s3:AbortMultipartUpload`，`s3:ListBucket` 改列在兩個環境相同的權限。
  - **驗證**：內容檢查。`grep -rn "ListBucket" apps/backend/src apps/backend/CLAUDE.md infra/README.md` 列出的每一處都和新的權限一致，沒有任何一處寫正式環境沒有 `s3:ListBucket`。
  - 執行紀錄（2026-12-13）：只改 `s3.py` 的 `read_json_lenient` docstring、`repository.py` 的 `read_cache_index` docstring、`apps/backend/CLAUDE.md` 的 S3 一般讀取說明，以及 `infra/README.md` 的 stack 一覽、照片函式政策說明、「測試專用的 S3 權限」列與「已經收斂的項目」。`grep -rn ListBucket` 的 8 筆都和新權限一致（`packager/service.py` 的「不需要 s3:ListBucket」講的是程式需求，仍然成立）。
- [x] 2.3 [after: 2.1] 照 design「後端版號 bump patch」，在 `apps/backend` 執行 `uv version --bump patch`，把後端版號從 2.1.6 改成 2.1.7，`pyproject.toml` 與 `uv.lock` 一起更新。
  - **驗證**：`apps/backend/pyproject.toml` 的 `version` 是 `2.1.7`；在 devcontainer 執行 `uv sync --locked` 不會失敗。
  - 執行紀錄（2026-12-13）：devcontainer 的 `uv version --bump patch --no-sync` 把版號從 2.1.6 改成 2.1.7，`pyproject.toml` 與 `uv.lock` 各改一行；`uv lock --check` 通過。
- [x] 2.4 [after: 2.2, 2.3] 完整檢查（design「合併前以合約測試驗收，合併後才在正式環境實測」的合併前部分）：
  - 在 devcontainer 執行後端 `unittest`（`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`）、`ruff check .`、`ruff format --check .`；`infra/contract` 的 `go test -race -count=1 . ./shared`；`cfn-lint infra/photo-resources.yaml`；`spectra coverage return-404-for-missing-job`。
  - **驗證**：每個指令結束碼都是 0；`spectra coverage` 沒有缺漏；測試數量記在這個任務底下。

  - 執行紀錄（2026-12-13，devcontainer）：後端 `unittest` 結束碼 0（Ran 337 tests，OK）；`ruff check .` 為 All checks passed；`ruff format --check .` 為 56 files already formatted；`infra/contract` 的 `go test -race -count=1 ./...`（含 `.` 與 `./shared`）6 個套件全部 ok；`cfn-lint infra/photo-resources.yaml` 沒有錯誤。在 worktree 根目錄執行 `spectra coverage return-404-for-missing-job --json`，結果 `annotated: 3, missing: 0`：「Compare the S3 access of the two roles」與範例「S3 access per role」在 `TestPackagerRoleS3Access`，「Grant bucket listing in production without a condition」在 `TestPhotoResourcesProductionPolicies` 與 `TestPackagerRoleInlinePolicy`。

## 3. 部署後驗收

- [x] 3.1 [after: 2.4] 合併並由 Backend CD 部署後端 2.1.7 到正式環境後，主對話確認部署並以 `curl` 驗收（design「合併前以合約測試驗收，合併後才在正式環境實測」的合併後部分）：
  - **部署**：這次合併的 Backend CD run 與部署正式環境的 job 都是 `success`；`backend-v2.1.7` release 存在，tag 指向合併 commit。
  - **網址**：只從 `apps/backend/.env` 讀 `API_GATEWAY_ID` 與 `AWS_REGION`，組成 `https://<API_GATEWAY_ID>.execute-api.<AWS_REGION>.amazonaws.com/default/api/photos`。輸出時不印出 API ID，也不讀取 `.env` 裡的 AWS 金鑰。
  - **請求**（不存在的 ID 用 `00000000-0000-4000-8000-000000000000`）：
    - `{"action": "status", "job_id": <不存在的 ID>}` 回 HTTP 404 `{"error": "任務不存在"}`。
    - `{"action": "package", "job_id": <不存在的 ID>, "indices": [0]}` 回 HTTP 404 `{"error": "任務不存在"}`。
    - `{"action": "package_status", "package_id": <不存在的 ID>}` 回 HTTP 404 `{"error": "打包任務不存在"}`。
    - 送出 `https://blog.naver.com/b_melda/224502579003` 並輪詢，任務變成 `completed`。
  - **驗證**：上述結果與時間記在這個任務底下；任何一項不符時，不勾選並記下實際回應。
  - 執行紀錄（2026-12-13，UTC）：PR #127 於 09:54:37 合併成 `da2b4d3`。Backend CD（run 49095342207）結論 `success`：`Build image` 09:57:24、`Deploy to production` 10:01:16、`Release Notes & GitHub Release` 10:03:20；`backend-v2.1.7` 於 10:03:13 發布，tag 指向 `da2b4d3`。10:03:41 對正式 API 驗收（網址取自 `.env` 的 `API_GATEWAY_ID` 與 `AWS_REGION`，沒有印出，也沒有讀取 AWS 金鑰）：

    | 請求 | 回應 |
    | --- | --- |
    | 不存在的任務查 `status` | HTTP 404 `{"error": "任務不存在"}` |
    | 不存在的任務送出 `package`（indices `[0]`） | HTTP 404 `{"error": "任務不存在"}` |
    | 不存在的打包任務查 `package_status` | HTTP 404 `{"error": "打包任務不存在"}` |
    | 送出 `b_melda/224502579003` 並輪詢 | 第 17 秒 `completed`，111 張 |
