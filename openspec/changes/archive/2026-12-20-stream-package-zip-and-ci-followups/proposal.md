## Problem

這個 change 合併處理 GitHub issue #71 與 #81，依使用者決定放在同一個 change。

**打包大型文章會失敗（#71）**

- 2026-12-18 在測試環境，AI 任務 `b_melda/224502579003` 解析出 111 張照片，在 Web 按「全部下載」後打包失敗。打包服務的 worker 跑了 13,744 ms、Max Memory Used 750 MB，打包文件的 `error` 是 `[Errno 28] No space left on device`。
- 同一次演練中，同一個任務只選 5 張可以完成；23 張的一般任務打包全部也能完成（82,847,249 bytes，9,286 ms，351 MB）。
- 正式環境的打包服務用同一份模板（`infra/photo-resources.yaml` 的 `PackagerFunction`，`EphemeralStorage.Size: 512`），照片多的文章在正式環境同樣下載不到。
- Web 的相簿畫面直接顯示 `[Errno 28] No space left on device` 這段錯誤原文，使用者看不懂，也不知道該怎麼做。

**CI 看守、維運文件與 spec 文字的後續（#81）**

- 平台發版線（PR #78）依合併門檻移出的 CI 看守補強與維運文件補強，都還沒做。2026-12-19 在 `main`（`d42e0b2`）逐項確認現況：
  - 9 項 CI 看守中，只有 cfn-lint 版本檢查的訊息遮蔽已由 #144 完成。CD 觸發來源唯一性、Backend CD 略過條件這兩項做了一部分，其餘都還沒做。
  - `infra/README.md` 有 9 個以 `rm -rf "$WORK_DIR"` 結尾的指令區塊，都沒有 `set -euo pipefail`，中間失敗也照樣清理、以成功結束。
  - 文件沒有寫：恢復正式節流前，要先讀部署中的模板；只重跑 release 之前，要先核對 stack 與 tag；預覽正式變更集時，要用乾淨的 worktree。
- 跨發版線的檢查有缺口：
  - Platform CD 部署前，不比對 API Gateway 的 AI 路由和 Go 處理器的路徑。`infra/contract/platform` 把 `/api/photos/agent` 寫死在測試裡，Go 端的 `TestInfraAI` 檢查只在 Backend Go CI 執行。
  - Backend CD 與 Backend Go CD 部署前，不等 `platform` 的匯出名稱對照。
- `aws-actions/configure-aws-credentials@v5` 以 Node.js 20 為目標，GitHub Actions 每次部署都輸出棄用 warning。
- 主 spec 有幾處文字和實作不一致：
  - `infrastructure-environments` 沒寫 `$default` 路由。
  - `backend-image-packaging` 同一條規則寫了兩次。
  - `backend-api-routes` 的 `Idempotency-Key` A／B 情境，對照片函式只剩形式上的檢查。
  - `backend-photo-extraction` 沒寫 `_async_worker` 是 `false` 時怎麼處理。
  - `backend-ai-photo-parser` 寫的「沒有 AI 標記的任務都可讀」範圍太寬。
- 測試輔助函式 `build_regular_job` 組出的是沒有 `parser` 的任務，名稱和內容不符。`routes/jobs.py` 的 `_AI_STATUS_CONFLICT_MESSAGE` 名稱與註解只寫 AI 任務，但一般任務也會回這一句。

## Root Cause

**打包失敗**

- `packager.fetcher.download_images` 把每張圖片先寫成 `/tmp` 底下的獨立檔案，`packager.archive.write_zip` 再以 `ZIP_DEFLATED` 把這些檔案壓成第二份 ZIP。寫 ZIP 時，`/tmp` 同時放著全部原圖與 ZIP，約是照片總大小的兩倍。
- Naver 的照片多是已壓縮的 JPEG，`ZIP_DEFLATED` 幾乎壓不小，只是多花 CPU。
- 打包服務的 `/tmp` 只有 512 MB，照片總大小超過約一半就會用完。
- `packager.worker.handle_package_worker` 最外層的 `except Exception` 把 `str(e)` 原樣寫進打包文件的 `error`，`GET /api/packages/{package_id}` 再原樣回給 Web。

**#81 各項**

- 是 PR #78 依「PR #78 的合併門檻」（`openspec/changes/archive/2026-12-08-04-add-platform-release-line/design.md`）延後的項目。
- 跨發版線的缺口來自每條 CD 只以 `workflow_run` 等自己那一個 CI：
  - Platform CI 只跑 `infra/contract` 的根套件與 `platform`，而 `platform` 用的 AI 路徑是寫死的值，不是 Go 處理器的值。
  - Backend CI 只跑根套件與 `shared`。
  - Backend Go CI 的合約 job 只跑根套件與 `aiparser`。
- spec 文字的不一致，來自後端 3.0.0–3.0.5 一路收斂行為時，有幾句沒有跟著更新。

## Proposed Solution

**打包（#71）**

- **邊下載邊寫入**：打包 worker 一次最多下載 8 張（維持現有的併發數），圖片內容放在記憶體，不再寫成 `/tmp` 的獨立檔案。每批下載完，就依相簿順序把成功的圖片寫進 `/tmp` 的 ZIP，釋放這一批的內容，再下載下一批。`/tmp` 只放一份 ZIP，峰值從約照片總大小的兩倍降到約一倍（依寫法推得的估計，演練以 ZIP 大小確認）。
- **改用 `ZIP_STORED`**：ZIP 不壓縮，ZIP 大小約等於照片總大小，也省下壓縮的時間。
- **暫存空間調到 2048 MB**：模板中打包服務函式的 `EphemeralStorage.Size` 從 512 調到 2048（使用者決定），暫存空間的上限從約 500 MB 提高到約 2 GB（估計：上限等於暫存空間扣掉少量餘裕）。照片函式與任務服務函式維持 512 MB。
- **執行時限維持 120 秒**（使用者決定）：能打包的大小是「暫存空間」與「120 秒內能下載並上傳完的大小」兩者中較小的。後者由測試環境演練量測；120 秒內完成不了約 2 GB 時，停下來請使用者決定調整時限或下修目標。
- **白話訊息加上錯誤代碼**：最外層的非預期例外，打包文件的 `error` 改寫成同一句白話訊息加上數字錯誤代碼，例如 `打包時發生錯誤，請稍後再試。（錯誤代碼：1001）`（使用者決定）。錯誤代碼以 Python `IntEnum` 定義，後端以代碼的數值查表得到它的意思：
  - `1000`：其他非預期的錯誤。
  - `1001`：暫存空間不足（`OSError`，`errno` 是 `ENOSPC`）。
  - `1002`：ZIP 上傳到 S3 失敗（`S3UploadFailedError`；上傳時連線中斷、逾時也由後端包成它）。
  - `1003`：圖片主機設定（`IMAGE_HOSTS`）無法使用。
- **一定會印出的失敗紀錄**：每次非預期失敗以 `helper.log_event` 印一行 `package_failed`，帶 `package_id`、`job_id`、例外類別、錯誤代碼與查表得到的意思，不帶例外原文。寫 ZIP 失敗（包含空間不足）時，整個打包直接失敗，不會被當成某張照片下載失敗。

這些改動直接消除「`/tmp` 同時放兩份」與「錯誤原文外露」兩個根本原因，不是只遮掉症狀。超過上限的文章仍會失敗，但會顯示白話訊息與錯誤代碼。

**#81**

依「跨發版線的關卡」的評估，選擇把檢查搬進對應的 CI（使用者決定），不建立發版線之間的共同關卡：

- `infra/contract/platform` 改以 Go 的原始碼解析器讀 `apps/backend-go/http.go` 的 `agentPhotoPath`，取代寫死的 `/api/photos/agent`。Platform CI 的指令不變，部署 API Gateway 之前就會比對 Go 處理器的路徑。
- Backend CI 與 Backend Go CI 加跑整個 `infra/contract/platform`。只改 Go 的路徑常數時，Backend Go CI 也會擋下。

CI 看守的補強：

- 失敗訊息只列名稱，不印原始值。
- 必要檢查的 checkout 只能取觸發的 commit。
- 必要步驟生效的 shell 只能是預設或 `bash`。
- 四條 CD 的觸發來源名稱，在 `.github/workflows` 裡只能各有一個。
- Backend CD 的略過條件，只准三個通知步驟使用。
- build job 以 `python3 -I -c` 用 `tomllib` 再讀一次 `pyproject.toml` 的版號，和 sed 讀到的不同就失敗，比照 Web CD 以 Node.js 交叉比對版號。
- 補映像輸入與平台略過報告的行為測試。
- `platform` 的匯出對照改成逐環境比對，條件求值不出來時檢查失敗。

維運文件：

- `infra/README.md` 的 9 個指令區塊改在 `set -euo pipefail` 的子 shell 執行，以 `trap` 清理暫存目錄。
- 補上恢復節流、重跑 release、預覽正式變更集的前置確認。

其他：

- `aws-actions/configure-aws-credentials` 升到 `v6`（`runs.using: node24`）。
- 修正上述 spec 文字，並改測試輔助函式與常數的名稱。「沒有 AI 標記的任務」的狀態查詢範例放進 `backend-job-service` 既有的範例表，`backend-ai-photo-parser` 只留引用。

## Success Criteria

- `apps/backend/tests/test_packaging_flow.py` 與 `apps/backend/tests/test_ai_image_download.py` 的新案例通過：
  - ZIP 的每個項目都是 `ZIP_STORED`，順序依相簿順序。
  - 每寫入一張後，暫存目錄裡只有 `images.zip`。
  - 非預期失敗時，打包文件的 `error` 是固定訊息加上對應的錯誤代碼，不含 `Errno` 與例外原文；標準輸出有一行 `package_failed`，帶例外類別、錯誤代碼與它的意思。
- `apps/backend/tests/test_packaging_error_codes.py` 確認四個錯誤代碼的數值與意思。
- `infra/contract/shared` 確認打包服務函式的 `EphemeralStorage.Size` 是 `2048`。
- `infra/contract/platform` 從 `apps/backend-go/http.go` 讀到 `agentPhotoPath`；暫時改掉 Go 常數或模板的 AI 路由，`go test ./platform` 都會失敗。
- 測試環境演練：
  - 111 張樣本 `b_melda/224502579003` 的「全部下載」完成，記錄 ZIP 大小、耗時與 Max Memory Used，並推算 120 秒內能完成的大小。
  - 23 張樣本 `edament/224238392216` 也完成，數字和 2026-12-18 的基準（9,286 ms、351 MB）並列。
- `cd infra/contract && go test -race -count=1 ./...` 通過。每項看守的新反例測試，在修正前先失敗、修正後通過，名稱列在 tasks。
- `apps/backend` 的 unittest 與 ruff 在 devcontainer 通過。`apps/backend-go` 的 `go test ./...` 通過。
- 合併後 Backend CD 部署 `backend-v3.0.6`，deploy job 不再出現 Node.js 20 的棄用 warning，正式環境打包一篇一般任務與一篇 AI 任務都成功。
- `spectra validate stream-package-zip-and-ci-followups` 通過。

## Impact

- Affected specs: `backend-image-packaging`、`backend-api-routes`、`backend-photo-extraction`、`backend-ai-photo-parser`、`backend-job-service`、`infrastructure-environments`、`delivery-pipelines`
- Affected code:
  - Modified:
    - .github/workflows/backend-ci.yml
    - .github/workflows/backend-go-ci.yml
    - .github/workflows/deploy-component.yml
    - .github/workflows/deploy-test.yml
    - .github/workflows/web-cd.yml
    - apps/backend/CLAUDE.md
    - apps/backend/pyproject.toml
    - apps/backend/src/packager/archive.py
    - apps/backend/src/packager/fetcher.py
    - apps/backend/src/packager/repository.py
    - apps/backend/src/packager/worker.py
    - apps/backend/src/routes/jobs.py
    - apps/backend/src/storage/s3.py
    - apps/backend/tests/flow_fakes.py
    - apps/backend/tests/test_ai_image_download.py
    - apps/backend/tests/test_invocation_log_scope.py
    - apps/backend/tests/test_job_service_writes.py
    - apps/backend/tests/test_job_service.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/tests/test_photo_function_entry.py
    - apps/backend/tests/test_resource_routes.py
    - apps/backend/uv.lock
    - infra/contract/platform/api_gateway_test.go
    - infra/contract/platform/doc.go
    - infra/contract/platform/exports_test.go
    - infra/contract/shared/photo_resources_test.go
    - infra/contract/workflows/backend_cd_test.go
    - infra/contract/workflows/backend_ci_test.go
    - infra/contract/workflows/backend_go_ci_test.go
    - infra/contract/workflows/checkout_uv_rules_test.go
    - infra/contract/workflows/deploy_component_test.go
    - infra/contract/workflows/helpers_test.go
    - infra/contract/workflows/image_inputs_behavior_test.go
    - infra/contract/workflows/infra_ci_test.go
    - infra/contract/workflows/platform_cd_test.go
    - infra/contract/workflows/platform_ci_test.go
    - infra/contract/workflows/release_lines_test.go
    - infra/contract/workflows/skip_steps_behavior_test.go
    - infra/photo-resources.yaml
    - infra/README.md
  - New:
    - apps/backend/src/packager/error_codes.py
    - apps/backend/tests/test_packaging_error_codes.py
    - infra/contract/platform/go_handler_path_test.go
    - infra/contract/workflows/ci_trigger_names_test.go
    - infra/contract/workflows/version_cross_check_behavior_test.go
  - Removed: none
