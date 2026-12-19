## Context

- **來源**：change `06-retire-photo-function-routes` 的決策「開 issue 移除過渡用的舊任務分支」開了 #186，記下兩段只為 03、04 之前建立的任務保留的分支，以及刪除條件「`jobs/` 底下已經沒有缺少 `parser` 欄位的任務文件」。
- **條件已達成**：2026-12-19 約 10:45 UTC 以 `naver-readonly` 讀正式環境 `jobs/*/*_results.json`，8 份任務文件都有 `parser`；早上 07:08 UTC 還在的 3 份已被 S3 生命週期刪除（實際查詢的結果）。
- **兩段分支的現況**（`apps/backend/src/jobs/service.py`）：
  - `_stored_parser(job)`：任務文件完全沒有 `parser` 欄位時回 `"regular"`，給 `create_submission` 的重送比對與 `claim` 的比對用。change `02-accept-regular-jobs-in-job-service` 的決策「一般任務沿用 create 與 claim，parser 加上 "regular"」加入它，理由是 03 部署當下已排進佇列的舊任務要能被新的擷取 worker 認領。
  - `regular_job_deadline(job)`：一般任務的 `expires_at` 不是整數時，改用 `created_at` 加 `REGULAR_JOB_LIFETIME_SECONDS`（300 秒），兩者都沒有就沒有期限。只有逾期收斂（`_is_expired`，給狀態查詢 `get` 與 `get_packageable` 用）用它；AI 任務走 `is_ai_job_expired`，缺整數 `expires_at` 就是 `MalformedJobError`。`create`、`claim`、`complete`、`fail` 不論任務種類都經 `_ai_job_deadline`，缺整數 `expires_at` 就回 `malformed`。
- **已經依賴這兩段分支的測試**：`test_extraction_flow.py` 的 `build_job_document`、`test_extraction_deadline.py` 的 `build_regular_job`、`test_browser_cleanup.py` 的 `seed_processing_job` 建立的任務沒有 `parser`，再讓擷取 worker 以 `"regular"` 認領；`test_packager_service.py` 的 `regular_job_document` 與 `test_packaging_flow.py` 的 `build_job_document` 建立的處理中一般任務沒有 `expires_at`，預期打包回 409「照片擷取尚未完成」；`test_job_service_writes.py` 有一批「沒有 parser 的舊任務」案例；`test_regular_job_submission.py` 的 `test_treat_a_stored_job_without_parser_as_regular`；`test_regular_job_expiry.py` 有 3 列以 `created_at` 推算或沒有期限的案例（2026-12-19 讀原始碼確認）。

## Goals / Non-Goals

**Goals:**

- 刪除 `_stored_parser` 與 `created_at` 退路，`create`、`claim` 不再把沒有 `parser` 的任務當成一般任務。
- 期限規則只剩一套：處理中的任務一律以整數 `expires_at` 判斷，缺少就是資料格式錯誤，不分 `parser`。
- 狀態查詢與打包的資料格式錯誤訊息拿掉「AI」，兩種任務共用。
- 共用範例、Go 略過清單、spec、文件與測試和程式一致。

**Non-Goals:**

- Web 的兩個過時註解（留到下一次 Web 發版，見 proposal）。
- 共用案例 `legacy_completed_without_ai_fields` 與「The job service stores claimed results」的「Logged parser」範例：刪除分支之後兩者的行為不變（理由見 proposal 的 Non-Goals）。
- `infra/README.md` 的歷史演練紀錄。
- 擷取 worker 忽略舊事件帶的 `blog_url` 的處理：那不是 #186 列的分支，忽略一個欄位也沒有維護成本。

## Decisions

### 沒有 parser 欄位的任務和任何請求都不符

`create_submission` 的重送比對與 `claim` 的比對直接用 `job.get("parser")` 和請求的 `parser` 比較；保存的任務沒有 `parser` 欄位時，值是 `None`，和 `"ai"`、`"regular"` 都不同，回 `conflict`（`field: "parser"`），任務不變。刪除 `_stored_parser` 與 `service.py` 的 `_REGULAR_PARSER`；`jobs/client.py` 與 `jobs/submission.py` 各自的 `_REGULAR_PARSER` 是請求要送的值，保留。

- 這推翻 change `02-accept-regular-jobs-in-job-service` 的決策「一般任務沿用 create 與 claim，parser 加上 "regular"」裡「沒有 `parser` 的舊任務當成 `"regular"`」那一點；那個決策的其他內容（`parser` 接受 `"regular"`、一般任務沿用 `create` 與 `claim`）不變，所以不標成取代整個決策。那一點的理由是 03 部署當下已排進佇列的舊任務，這些任務已經不存在。
- 替代方案：保留 `_stored_parser`。不採用：條件已經達成，留著只會讓 spec、範例與測試多一種永遠不會出現的情況。

### 期限規則不分任務種類，缺整數 expires_at 一律是資料格式錯誤

**Supersedes**: expire-and-clean-regular-extraction / 一般任務的期限是建立後 5 分鐘，舊任務以 created_at 推算

`_is_expired(job, now)` 改成：任務不是 `processing` 就不算逾期；是 `processing` 就以 `_job_deadline(job)`（由 `_ai_job_deadline` 改名，訊息改成不帶「AI」）判斷，`expires_at` 缺少、不是整數或是布林值時拋出 `MalformedJobError`。刪除 `regular_job_deadline`、`is_ai_job_expired` 與 `REGULAR_JOB_LIFETIME_SECONDS`。狀態查詢與 `get_packageable` 原本就經 `_converge_or_raise_malformed` 把這個例外轉成資料格式錯誤，不必改。

- 被取代的決策原本有兩部分：一般任務 5 分鐘的期限已由 change 04 改成 480 秒（`SUBMISSION_LIFETIME_SECONDS`），以 `created_at` 推算舊任務的退路由這次刪除，所以整個決策不再適用。
- 這和 `create`、`claim`、`complete`、`fail` 現在的做法相同（缺整數 `expires_at` 一律回 `malformed`），也符合 `photo-jobs` 的「Both kinds of photo jobs use the same routes and deadline」。
- 替代方案：缺期限的一般任務維持不收斂。不採用：任務會永遠停在處理中，正是被取代的決策當初否決「永不逾期」的理由。

### 資料格式錯誤的訊息拿掉「AI」，兩種任務共用

狀態查詢回 500 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`；打包路由回 500 `{"error": "任務資料格式錯誤，無法打包。"}`，打包 worker 把打包標成失敗時也寫這一句。常數改名：`routes/jobs.py` 的 `_AI_STATUS_MALFORMED_MESSAGE` 改成 `_STATUS_MALFORMED_MESSAGE`，`packager/service.py` 的 `AI_PACKAGE_MALFORMED_MESSAGE` 改成 `PACKAGE_MALFORMED_MESSAGE`。說明與 debug 訊息裡的「AI 欄位格式錯誤」改成「任務資料格式錯誤」。

- 擁有者 2026-12-19 選擇這個做法（三個選項裡的建議項）。
- 替代方案：依任務種類各一句。不採用：`MalformedJobError` 要多帶任務種類，資料格式錯誤只在任務文件壞掉時出現，分開沒有好處。

### 先讓測試任務帶 parser 與整數期限，再刪分支

先把測試事先保存的一般任務都加上 `parser: "regular"`（擷取測試的 `build_job_document`、`build_regular_job` 等），打包測試的處理中一般任務另外加上整數 `expires_at`。這一步在舊程式下照樣通過，代表測試不再依賴 `_stored_parser` 與 `created_at` 退路；之後刪除分支時，只剩「專門測舊任務」的案例要改。順序照 expand → contract：每一步結束時全部測試都通過。

### 共用範例刪除 claim_legacy_without_parser，不另加 conflict 範例

刪除 `contracts/job/operations.json` 的 `claim_legacy_without_parser`，Go 的 `examplesNotSentByGoClient` 同時拿掉它（清單名稱不在檔案裡時 Go 測試會失敗，兩邊要在同一個 commit 改）。不另加「沒有 `parser` 的任務被認領回 `conflict`」的共用範例：Go 不會認領一般任務，這種任務也不會再出現，Python 的 `test_job_service_writes.py` 涵蓋就夠了。`contracts/job/README.md` 的「九個」改成「八個」。

### 合併前再確認一次刪除條件

開 PR 之後、合併之前，再以 `naver-readonly` 讀一次正式 `jobs/*/*_results.json`，確認沒有缺少 `parser` 的任務文件，結果記在 tasks.md。理由：#186 的條件要在部署當下成立；後端 3.0.0 起不會再產生這種文件，所以這次確認只是保險。

## Implementation Contract

**行為（部署之後呼叫端看到的）：**

| 情況 | 結果 |
| --- | --- |
| `create` 重送，保存的任務沒有 `parser` 欄位（請求 `parser` 是 `"ai"` 或 `"regular"`） | `conflict`，`field: "parser"`，任務不變；任務服務的 `POST /api/photos` 因此回 409「這次送出與先前的請求衝突，請重新送出一次。」 |
| `claim` 認領沒有 `parser` 欄位的任務（請求 `parser` 是 `"ai"` 或 `"regular"`） | `conflict`，`field: "parser"`，任務不變；擷取 worker 印 `claim_refused`（`error_code: "conflict"`）後結束 |
| `GET /api/jobs/{job_id}`，處理中的任務（不論 `parser`，包括沒有 `parser`）`expires_at` 缺少、不是整數或是布林值 | HTTP 500 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，帶 `Cache-Control: no-store`，不寫入任務 |
| `get_packageable`，同上的任務 | `malformed`（訊息「任務資料格式錯誤」）；`POST /api/packages` 回 500 `{"error": "任務資料格式錯誤，無法打包。"}`，不查快取、不建立打包；打包 worker 把打包標成失敗，錯誤是同一句 |
| 處理中的任務有整數 `expires_at` | 和現在相同：現在時間大於等於它就收斂成逾時失敗，否則不寫入 |
| 已完成、已失敗的任務（包括沒有 `parser` 或 `expires_at` 的） | 和現在相同：不看期限，照保存的狀態回答 |
| `complete`、`fail` 寫回結果、`save_extraction_log` | 和現在相同（本來就不看 `parser`） |
| `job_result_ignored` 的 `parser` 欄位 | 和現在相同：任務文件沒有 `parser` 時是 `null` |

**介面（名稱，不靠行號）：**

- `jobs/service.py` 刪除：`_stored_parser`、`_REGULAR_PARSER`、`regular_job_deadline`、`is_ai_job_expired`、`REGULAR_JOB_LIFETIME_SECONDS`；`_ai_job_deadline` 改名 `_job_deadline`；`_is_expired` 不再依 `parser` 分流。`_stored_parser_or_none`、`timeout_result`（`elapsed_time` 仍用 `created_at`）、`SUBMISSION_LIFETIME_SECONDS` 不變。
- 常數改名：`routes/jobs.py` 的 `_STATUS_MALFORMED_MESSAGE`、`packager/service.py` 的 `PACKAGE_MALFORMED_MESSAGE`，值見上表。
- `contracts/job/operations.json` 少一個範例 `claim_legacy_without_parser`；Go 的 `examplesNotSentByGoClient` 剩八個名稱。

**驗收：**

- devcontainer 內 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 全部通過，`ruff check` 與 `ruff format --check` 乾淨；`apps/backend-go` 的 `go test ./...` 通過；`spectra validate remove-legacy-job-branches` 通過。
- 新的測試涵蓋上表前四列：沒有 `parser` 的任務被 `create` 與 `claim` 回 `conflict`、處理中一般任務缺整數 `expires_at` 時狀態查詢回 500 新訊息且不寫入、打包回 500 新訊息。
- 以 `grep -rnE '_stored_parser\(|regular_job_deadline|REGULAR_JOB_LIFETIME_SECONDS|is_ai_job_expired|AI 任務資料格式錯誤|claim_legacy_without_parser' apps/backend/src apps/backend/tests apps/backend-go contracts` 搜尋，沒有任何結果。
- 正式環境部署後，送一篇一般任務能完成並打包，任務服務與打包服務的日誌沒有錯誤。不另送 AI 任務：AI 任務的路徑只換了訊息與期限函式的名稱，由測試涵蓋，正式送一篇會產生解析費用。

**範圍：**

- 包含：上面的程式、測試、共用範例、Go 的略過清單（只改 `_test.go`）、spec 八個需求（三個 capability）、`apps/backend` 與 `apps/backend-go` 的文件、`contracts/job/README.md`、Python patch 版號。
- 不包含：Web、平台模板、`infra/photo-resources.yaml`、Go 的正式程式與版號、`legacy_completed_without_ai_fields`、`infra/README.md` 的歷史紀錄。

## Risks / Trade-offs

- [合併到部署之間又出現沒有 `parser` 的任務文件] → 後端 3.0.0 起只有 `create` 會建立任務，一定寫入 `parser`；合併前再以唯讀檢查確認一次（見「合併前再確認一次刪除條件」）。
- [資料格式錯誤的訊息改了，AI 任務看到的文字也不同] → 只在任務文件壞掉時出現；`apps/web/src` 沒有比對這兩句（2026-12-19 搜尋），Web 的行為不變。
- [Go 測試的略過清單和共用範例不同步] → 同一個任務、同一個 commit 修改兩邊，驗收時跑 `go test ./...`。
- [擷取測試沒有全部改到，刪分支之後才失敗] → 先做「測試任務帶 parser」那一步並跑完整測試，再刪分支；刪完再跑一次完整測試。

## Migration Plan

- **部署**：一個 PR，Backend CD 以 `backend-v3.0.5` 換三支 Python 函式的映像；模板與參數檔都不改，不必排順序。
- **合併前**：以 `naver-readonly` 再確認一次 `jobs/` 沒有缺少 `parser` 的任務文件，記在 tasks.md。
- **回復**：revert 這個 PR，再把後端版號改成比最新的 `backend-v*` tag 更新的 patch（照 `infra/README.md` 的「標準回復」，不要用 `uv version --bump patch` 從 revert 後的 3.0.4 推）。舊程式接受新程式寫出的所有任務文件（都有 `parser` 與整數 `expires_at`），回復是安全的；回復下限不變。
