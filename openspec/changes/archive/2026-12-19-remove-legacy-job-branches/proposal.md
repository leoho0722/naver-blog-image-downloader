## Summary

移除任務規則裡只為 03、04 之前建立的舊任務保留的兩段過渡分支（#186）：保存的任務沒有 `parser` 欄位就當成一般任務，以及一般任務沒有整數 `expires_at` 時用 `created_at` 加 300 秒推算期限。刪除之後，所有任務只用同一條期限規則：處理中的任務一定要有整數 `expires_at`，沒有就是資料格式錯誤，狀態查詢與打包的錯誤訊息也拿掉「AI」兩個字。

## Motivation

- **刪除條件已經達成**：#186 的條件是「`jobs/` 底下已經沒有缺少 `parser` 欄位的任務文件」。2026-12-19 07:08 UTC 還有 3 份；同日約 10:45 UTC 以 `naver-readonly` 唯讀重查，`jobs/` 只剩 8 份任務文件，每一份都有 `parser`（實際查詢的結果）。
- **之後也不會再出現**：後端 3.0.0（change `04-forward-photo-submissions-to-job-service`）起，任務只由任務服務的 `create` 建立，每一份都帶 `parser`（`"ai"` 或 `"regular"`）與整數的 `expires_at`（建立時間加 480 秒）；寫入操作都保留這兩個欄位。
- **兩段分支只剩維護成本**：
  - `jobs/service.py` 的 `_stored_parser`（沒有 `parser` 欄位當成 `"regular"`）讓 `create` 的重送比對與 `claim` 的比對多一種情況要測、要寫進 spec。
  - `regular_job_deadline` 的 `created_at` 退路與常數 `REGULAR_JOB_LIFETIME_SECONDS`（300 秒），讓一般任務與 AI 任務的期限規則分成兩套：狀態查詢與打包對一般任務用一套（缺期限就用 `created_at` 推算，兩者都沒有就永遠不逾期），`create`、`claim`、`complete`、`fail` 卻對兩種任務都要求整數 `expires_at`、缺少就回 `malformed`。
  - 共用範例 `contracts/job/operations.json` 的 `claim_legacy_without_parser`，以及 Go 測試為了略過它而列的名稱。
- **兩種任務都永遠不逾期是已經否決過的做法**：change `expire-and-clean-regular-extraction` 的決策「一般任務的期限是建立後 5 分鐘，舊任務以 created_at 推算」不採用「舊任務沒有 `expires_at` 就永不逾期」，理由是任務會永遠停住。現在 `created_at` 退路要刪，缺期限的一般任務改回報資料格式錯誤，和 AI 任務相同，就不會永遠停住。

## Proposed Solution

- **parser 比對**（`apps/backend/src/jobs/service.py`）：刪除 `_stored_parser` 與 `_REGULAR_PARSER`，`create` 的重送比對與 `claim` 的比對直接比較保存的 `parser` 欄位。保存的任務沒有 `parser` 欄位時，和任何請求都不符，回 `conflict`（`field: "parser"`）。`_stored_parser_or_none` 保留：它把任務文件裡實際的 `parser` 寫進 `job_result_ignored` 紀錄，沒有欄位時照實記成 `null`。
- **期限規則**（同一個檔案）：刪除 `regular_job_deadline`、`is_ai_job_expired` 與 `REGULAR_JOB_LIFETIME_SECONDS`。所有處理中的任務（不論 `parser`）都以整數 `expires_at` 判斷是否逾期；`expires_at` 缺少、不是整數或是布林值時，狀態查詢與 `get_packageable` 回報資料格式錯誤（`MalformedJobError`），不寫入任務。逾時結果的 `elapsed_time` 仍用 `created_at` 計算，不受影響。
- **錯誤訊息拿掉「AI」**：狀態查詢的「AI 任務資料格式錯誤，無法查詢狀態。」改成「任務資料格式錯誤，無法查詢狀態。」；打包的「AI 任務資料格式錯誤，無法打包。」改成「任務資料格式錯誤，無法打包。」（打包路由與打包 worker 共用）。資料格式錯誤現在兩種任務都會發生，AI 任務看到的也是這兩句。
- **共用範例與 Go 測試**：刪除 `contracts/job/operations.json` 的 `claim_legacy_without_parser`；`apps/backend-go/job_service_client_test.go` 的 `examplesNotSentByGoClient` 拿掉這個名稱（Go 測試在清單名稱不存在時會失敗，所以兩邊一起改）。`contracts/job/cases.json` 裡沒有以 `created_at` 推算期限的案例（2026-12-19 實際檢查，6 個案例的處理中任務都有整數 `expires_at`），不用改。
- **測試**：
  - 先讓測試事先保存的一般任務都帶 `parser: "regular"`：`test_extraction_flow.py`、`test_extraction_deadline.py`、`test_browser_cleanup.py` 現在用沒有 `parser` 的任務讓 worker 以 `"regular"` 認領，刪除分支之後會得到 `conflict`。打包測試（`test_packager_service.py`、`test_packaging_flow.py`）的處理中一般任務另外加上整數 `expires_at`，否則刪除 `created_at` 退路之後會從 409 變成資料格式錯誤。
  - 把驗證「沒有 `parser` 當成 `regular`」的案例改成驗證回 `conflict`（`test_job_service_writes.py`、`test_regular_job_submission.py`）。
  - 把以 `created_at` 推算期限的案例改成驗證資料格式錯誤（`test_regular_job_expiry.py`）。
  - 改兩句錯誤訊息的斷言（`test_resource_routes.py`、`test_ai_packaging.py`）。
- **spec**：修改八個需求。
  - `backend-job-service`：「The job service answers internal requests」「The job service answers the job status route」「The job service creates and replays submitted jobs」「The job service lets one worker claim a job」。
  - `backend-photo-extraction`：「The job status route reports the stored regular job」「Regular jobs end at their deadline」。
  - `backend-image-packaging`：「The packaging service answers the package routes」「Packaging settles an expired regular job before checking it」。
- **文件**：`apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、`apps/backend-go/CLAUDE.md`、`contracts/job/README.md` 裡描述舊任務退路、300 秒推算、九個略過範例與兩句舊訊息的段落。
- **版號**：Python patch，`3.0.4 → 3.0.5`。只移除舊任務用的分支，新任務的行為不變；兩句錯誤訊息只在任務資料壞掉時出現。只改 `_test.go` 不屬於 Go 的部署內容，不 bump Go。

## Non-Goals

- **Web 的兩個過時註解**（`apps/web/src/lib/api/photos.ts`、`apps/web/src/lib/api/client.ts`）：#186 決定留到下一次 Web 發版時一起改。只改註解沒有 bump，Web CD 每次都會以 warning 列出還沒部署的檔案；為了註解 bump Web 又不值得。
- **共用案例 `legacy_completed_without_ai_fields`**（`contracts/job/cases.json`）：這是已完成、沒有 `parser` 與 `expires_at` 的任務。狀態查詢與打包已完成的任務不看期限，也不比對 `parser`，刪除兩段分支之後它的結果不變；Go 的 `TestSubmitErrorResponsesUsePlainLanguage` 也借用它的 `job_id` 與 `blog_url`（任務服務的回答是替身指定的，不依賴這兩段分支）。這次不動它。
- **`backend-job-service` 的「The job service stores claimed results」**：它的範例「Logged parser」有一列是沒有 `parser` 的失敗任務，紀錄的 `parser` 是 `null`。`_stored_parser_or_none` 保留，這個行為不變，所以這個需求不改。
- **`infra/README.md` 的歷史紀錄**：演練步驟裡寫的「AI 任務資料格式錯誤」是當時的紀錄，照實保留。

## Alternatives Considered

- **缺期限的一般任務維持不收斂**（任務一直是處理中，狀態查詢回 200）：改動最少，但任務會永遠停住，是 `expire-and-clean-regular-extraction` 已經否決的做法。不採用。
- **當成資料格式錯誤，但訊息依任務種類各一句**（AI 任務維持原本兩句，一般任務另用兩句）：`MalformedJobError` 要多帶任務種類，路由要依它挑訊息，程式與測試都多一層。資料格式錯誤只在任務文件壞掉時出現，分開兩句沒有好處。擁有者 2026-12-19 選擇共用一句、拿掉「AI」。

## Impact

- Affected specs:
  - `backend-job-service`
  - `backend-photo-extraction`
  - `backend-image-packaging`
- Affected code:
  - Modified:
    - apps/backend/src/jobs/service.py
    - apps/backend/src/jobs/api.py
    - apps/backend/src/jobs/client.py
    - apps/backend/src/jobs/errors.py
    - apps/backend/src/data_models.py
    - apps/backend/src/routes/jobs.py
    - apps/backend/src/routes/packages.py
    - apps/backend/src/packager/service.py
    - apps/backend/src/packager/worker.py
    - apps/backend/src/extraction/naver.py
    - apps/backend/tests/test_job_service_writes.py
    - apps/backend/tests/test_regular_job_submission.py
    - apps/backend/tests/test_regular_job_expiry.py
    - apps/backend/tests/test_extraction_flow.py
    - apps/backend/tests/test_extraction_deadline.py
    - apps/backend/tests/test_browser_cleanup.py
    - apps/backend/tests/test_packager_service.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/tests/test_job_service.py
    - apps/backend/tests/test_resource_routes.py
    - apps/backend/tests/test_ai_packaging.py
    - apps/backend/tests/test_flow_fakes_lambda.py
    - apps/backend/tests/test_job_operation_contracts.py
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend-go/job_service_client_test.go
    - apps/backend-go/CLAUDE.md
    - apps/backend-go/README.md
    - contracts/job/operations.json
    - contracts/job/README.md
  - New: 無
  - Removed: 無
