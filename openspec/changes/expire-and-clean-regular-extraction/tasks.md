## 1. 確認原因

- [x] 1.1 查出 #98 的 4 個測試環境任務當時為什麼停在 `processing`，結果記在這個任務底下（design 的 Open Questions）：
  - **前置**：讀測試環境日誌要用 `naver-prod-deployer`，這組金鑰平時停用。先詢問使用者，取得同意後由使用者以 `naver-root` 暫時啟用，用完停用。使用者不同意時，記下「未查」與原因，不阻擋後續任務。
  - **做法**：以 `aws logs filter-log-events --profile naver-prod-deployer` 查測試環境照片函式的日誌群組。時間範圍取 #64 文章調查送出 19 篇的時段，時段以 PR #95 說明與 `unify-packaging-rules` 任務 1.1 的紀錄為準。
    - 測試環境沒有開 `DEBUG_MODE`，日誌裡沒有 job_id，所以改查這三種行：`Task timed out`、`Runtime exited`／`signal: killed`、`REPORT`（含 `Max Memory Used`）。
  - **驗證**：任務底下記錄查詢指令（不含金鑰）、時間範圍、三種行各有幾筆、最高的 `Max Memory Used`，以及結論：逾時、記憶體用完、兩者都有，或查不到。
  - 查詢紀錄（2026-12-13）：
    - 金鑰：使用者在這次 apply 同意後，以 `naver-root` 暫時啟用 `naver-prod-deployer`，查完立即停用，已確認回到 `Inactive`。
    - 日誌群組：`/aws/lambda/test-photo-resources-python-photo-parser`（`ap-northeast-1`）。
    - 時間範圍：2026-12-10 00:00–16:00 UTC（`--start-time 1796860800000 --end-time 1796918400000`）。依據是 PR #95 建立於 2026-12-10 15:45 UTC，#98 建立於 2026-12-11 00:55 UTC、寫「約 10 小時後仍是 processing」。範圍內實際有紀錄的時段是 14:31–15:32 UTC。
    - 指令（三種篩選各執行一次）：`aws logs filter-log-events --profile naver-prod-deployer --region ap-northeast-1 --log-group-name /aws/lambda/test-photo-resources-python-photo-parser --start-time 1796860800000 --end-time 1796918400000 --filter-pattern '<篩選>'`
    - 各篩選的筆數：
      - `"Task timed out"`：0 筆。
      - `?"Runtime exited" ?"signal: killed"`：0 筆。
      - `REPORT`：410 筆。其中 12 筆帶 `Status: error`、`Error Type: Runtime.OutOfMemory`，`Max Memory Used` 2047–2048 MB，等於函式上限 2048 MB；這 12 次呼叫各跑了 5.9–11.1 秒。410 筆裡最長的呼叫約 12.5 秒，沒有接近 120 秒的。
    - 最高的 `Max Memory Used`：2048 MB。
    - 12 筆記憶體用完的分布：14:32–14:40 有 6 筆、15:23–15:31 有 6 筆，各在同一個執行環境。每 3 筆一組，間隔約 1 分鐘、再約 2 分鐘，和 Lambda 非同步呼叫預設的 2 次重試相符。推測是 4 個任務各 3 次（日誌沒有 job_id，無法逐一對應）。
    - 記憶體用完之後，同一個執行環境的下一次呼叫只用約 92 MB，表示執行環境已重啟；之後的重試仍然在約 10 秒內用完 2048 MB。
    - 記憶體的累積也看得到：14:36 起同一個執行環境連續 3 次擷取的 `Max Memory Used` 是 828 → 1228 → 1457 MB，下一次就記憶體用完。
    - 結論：記憶體用完，不是逾時。新版 Lambda 把記憶體用完記在 `REPORT` 行的 `Error Type: Runtime.OutOfMemory`，不會印出 `Runtime exited`。
      - 這 4 篇文章從乾淨的執行環境重試也會用完 2 GB，所以跨擷取的累積（#97）不是唯一原因，文章本身就超過 2 GB。
      - 這個 change 的期限收斂不依賴這個結果，這類任務仍會在 5 分鐘期限後變成 `failed`。背景計時救不了記憶體用完的情況，因為整個行程會被直接停掉，計時器也跟著停止。
      - 要讓這類文章擷取成功，需要另外處理記憶體，不在這個 change 的範圍內（Non-Goals 不改記憶體與 Chromium 參數）。
- [x] 1.2 用正式映像在本機實測瀏覽器把暫存檔與行程留在哪裡，確認 design「瀏覽器暫存檔集中到專用目錄，開始前與結束後刪除」的假設：
  - **做法**：在 `apps/backend` 以 `docker build` 建出映像，以 `--entrypoint python` 執行一段放在 scratchpad 的腳本：
    - 腳本以和 `extraction/naver.py` 相同的參數啟動 Chromium，開一個 `data:` 網址的頁面，不連 Naver。
    - 分別在三種情況下列出 `/tmp` 的內容與 `ps` 的瀏覽器行程：
      1. `TMPDIR` 指向 `/tmp/naver-extraction` 並正常關閉
      2. 同樣的 `TMPDIR`，但不呼叫 `browser.close()`、直接離開 `sync_playwright()`
      3. 不設定 `TMPDIR`
  - **驗證**：任務底下記錄三種情況下 `/tmp` 出現的項目與留下的行程。結論二選一：
    - 「設定檔目錄與其他暫存檔都在 `/tmp/naver-extraction` 底下」，照 design 實作
    - 「有項目落在專用目錄以外」，列出名稱後以 `/spectra-ingest` 改成刪除已知名稱，再進行 4.2
  - 實測紀錄（2026-12-13）：
    - 映像：以 `git archive HEAD apps/backend` 匯出到 scratchpad 後 `docker build`（正式 Dockerfile，Playwright 1.65.3，Chromium 是 `chromium_headless_shell-1255`）。本機是 arm64，Lambda 是 x86_64；兩者的 Playwright 與 Chromium 版本相同，暫存檔的位置不受架構影響。
    - 執行：每種情況各開一個全新的容器，`--entrypoint /opt/venv/bin/python`。分兩種模式各跑一次：
      - 一般模式：根目錄可寫。
      - 接近 Lambda 的模式：`--read-only --tmpfs /tmp`，只有 `/tmp` 可寫。
      - 腳本在 driver 啟動前把 `TMPDIR` 設成專用目錄（先建立目錄），driver 啟動後還原，和 design 的做法相同。
      - 行程以掃描 `/proc/<pid>/cmdline` 列出命令列含 `ms-playwright` 或 `playwright/driver` 的行程。
    - 情況 1（專用目錄，正常關閉）：
      - 瀏覽器開著時，`/tmp` 第一層只多了 `naver-extraction`，裡面有 `playwright_chromiumdev_profile-*`（約 79 KB）與 `playwright-artifacts-*`（0 B）。一般模式另有 `pulse-*`（0 B），也在專用目錄裡。
      - 行程有 driver（`playwright/driver/node`）與 Chromium（`/ms-playwright/chromium_headless_shell-1255/...`）。
      - `browser.close()` 之後：設定檔與 artifacts 目錄被刪掉，Chromium 行程結束，driver 還在；一般模式留下空的 `pulse-*`。
      - 離開 `sync_playwright()` 之後：driver 也結束，沒有行程。專用目錄本身留著（空的，或只剩空的 `pulse-*`）。
    - 情況 2（專用目錄，不呼叫 `browser.close()`）：
      - 瀏覽器開著時和情況 1 相同。
      - 離開 `sync_playwright()` 之後，結果和情況 1 相同：設定檔與 artifacts 目錄被刪掉，driver 與 Chromium 都結束。
    - 情況 3（不設定 `TMPDIR`）：
      - 瀏覽器開著時，`playwright_chromiumdev_profile-*`（約 79 KB）與 `playwright-artifacts-*` 直接出現在 `/tmp` 第一層；一般模式另有 `pulse-*`。
      - 關閉後設定檔與 artifacts 被刪掉；一般模式的 `pulse-*` 留在 `/tmp`。
    - 補充情況（任務沒要求）：子行程開好瀏覽器後以 SIGKILL 停掉自己（接近 Lambda 模式）。
      - 停掉前，項目都在專用目錄裡。
      - 停掉後，driver 偵測到連線中斷，自己停掉 Chromium、刪掉設定檔，沒有留下行程。
      - 這次只停掉 Python 行程。Lambda 逾時或記憶體用完時，driver 與 Chromium 也會一起被停，沒有機會這樣清理，所以擷取開始前的清理仍然需要。
    - 結論：設定檔目錄與其他暫存檔都在 `/tmp/naver-extraction` 底下，照 design 實作。
      - 實作要注意：driver 以 `TMPDIR` 建立暫存目錄，所以專用目錄要在 driver 啟動前先建立；腳本這次是先建立才啟動。
      - 正常路徑下 Playwright 自己會清掉設定檔，所以要清理的是被中止時留下的項目。

## 2. 一般任務的期限與逾期收斂

- [x] 2.1 先寫測試，再改程式。新增 `apps/backend/tests/test_regular_job_expiry.py`，經由 `app.lambda_handler` 與 `packager_app.lambda_handler` 驗證需求「Regular jobs end at their deadline」、「Python accepts regular extraction jobs asynchronously」、「Status query reports the stored regular job」與「Packaging settles an expired regular job before checking it」的情境：
  - **`backend-photo-extraction`**：
    - 需求「Regular jobs end at their deadline」的兩個情境：「Settle an expired regular job on read」的範例表每列一個 `subTest`，以及「Keep a result written by another writer during settlement」。
    - 需求「Status query reports the stored regular job」的「Report an expired regular job as failed」與「Ask the client to retry when settlement keeps conflicting」。
  - **`backend-image-packaging`**：需求「Packaging settles an expired regular job before checking it」的三個情境。
  - **原檔要改的測試**：需求「Python accepts regular extraction jobs asynchronously」的「Submit a blog URL」測試在 `apps/backend/tests/test_extraction_flow.py`，補上 `expires_at` 等於 `created_at` 加 300 的斷言。
  - **寫法**：
    - 時間一律用固定時鐘。
    - 條件寫入的競爭，用 `tests/flow_fakes.py` 既有的 S3 替身做出來（實作前先讀過 AI 任務的競爭測試 `tests/test_ai_job_state.py`，照它的寫法）。
    - 每個測試方法上方加 `# spectra-scenario: <capability> / <scenario>`，有範例表的再加 `/ <example>` 那一行。
  - **驗證**：在 devcontainer 以 `-p test_regular_job_expiry.py` 執行。修改程式之前，任務底下要記錄：
    - 逾期相關的測試都失敗，失敗原因是任務仍是 `processing` 或沒有 `expires_at`
    - 「Keep rejecting a regular job that has not expired」通過
  - 修改程式前的執行紀錄（2026-12-13，devcontainer，`-p test_regular_job_expiry.py`）：7 個測試方法，`FAILED (failures=7)`。
    - 範例表 6 列中，失敗的 2 列是「`expires_at: 1300`、現在 1300」與「沒有 `expires_at`、現在 1300」，都是 `200 != 500`：任務仍是 `processing`。其餘 4 列本來就不該寫入，照常通過。
    - 「Keep a result written by another writer during settlement」：回應仍是 `processing`，沒有任何條件寫入。
    - 「Report an expired regular job as failed」：`200 != 500`。
    - 「Ask the client to retry when settlement keeps conflicting」：`200 != 503`。
    - 「Reject packaging for an expired regular job」：拒絕訊息是「照片擷取尚未完成，請稍後再試。」，因為任務仍是 `processing`。
    - 「Fail a package whose regular job expired after the request」：打包的錯誤訊息同樣是「尚未完成」，任務仍是 `processing`。
    - 「Keep rejecting a regular job that has not expired」：通過。
    - `test_extraction_flow.py` 的 `test_submit_blog_url`：兩個 subTest 都失敗，保存的任務文件沒有 `expires_at`。
- [x] 2.2 [after: 2.1] 依 design「一般任務的期限是建立後 5 分鐘，舊任務以 created_at 推算」與「逾期收斂沿用 AI 任務的條件寫入，規則放在 jobs.service」，在 `apps/backend/src/jobs/service.py` 實作一般任務的期限：
  - **行為**：
    - `create` 寫入 `expires_at`。
    - `get` 與 `get_packageable` 讀到逾期的 `processing` 一般任務時，以條件寫入改成 `failed` 與逾時結果。被搶先就重讀，最多 3 次。
    - 例外種類與 AI 任務相同。一般任務的期限欄位格式不對時，改用 `created_at` 推算，不拋 `MalformedJobError`。
  - **新增的公開函式**：
    - 算出任務期限
    - 組出逾時結果
    - worker 開始前讀取任務（只回傳存在且為 `processing` 的任務，不收斂、不寫入）
  - **既有測試**：一般 `processing` 任務的建立時間太舊、在真實時鐘下會被判定逾期時，改成固定時鐘或較新的 `created_at`。每個改動的理由要能對應到「建立時間太舊」。
  - **驗證**：
    - 2.1 的測試全部通過。
    - `test_extraction_flow.py`、`test_packaging_flow.py`、`test_packager_service.py`、`test_package_forwarding.py`、`test_ai_job_state.py`、`test_ai_packaging.py`、`test_architecture_boundaries.py` 全部通過。

## 3. worker 的開始前檢查與完成期限

- [x] 3.1 依 design「dispatch 把 Lambda context 交給 worker」，把 Lambda context 一路傳到 worker：
  - **行為**：
    - `workers.dispatch(event, worker_types, context)` 以 `handler(event, context)` 呼叫 worker。
    - `app.lambda_handler` 與 `packager_app.lambda_handler` 傳入自己收到的 context。
    - 打包 worker 收下 context 但不使用，行為不變。
  - **測試替身**：`tests/flow_fakes.py` 的 `lambda_context` 補上 `get_remaining_time_in_millis()`，預設回傳 120 秒，也可以指定；`tests/test_workers.py` 與其他直接呼叫 `dispatch` 的測試跟著傳入 context。
  - **驗證**：`test_workers.py`、`test_extraction_flow.py`、`test_packaging_flow.py`、`test_invocation_log_scope.py`、`test_malformed_request_body.py` 全部通過，`worker_event_ignored` 的輸出不變。
- [x] 3.2 [after: 2.2, 3.1] 先寫測試，再改程式。新增 `apps/backend/tests/test_extraction_deadline.py`，經由 `app.lambda_handler` 驗證需求「Extraction worker publishes the job result」的新情境：
  - **涵蓋的情境**：
    - 「Skip a job that a retry finds already settled or expired」：範例表每列一個 `subTest`。
    - 「Mark the job failed before Lambda stops the extraction」。
    - 「Finish before the job deadline when it comes first」。
  - **原檔要改的測試**：`apps/backend/tests/test_extraction_flow.py` 的「Skip the update for a job that no longer exists」改名為「Skip a job that no longer exists」，註記一併改名，並補上「沒有開始擷取」的斷言。
  - **寫法**：
    - 擷取卡住，用替身等在一個 `threading.Event` 上來模擬。
    - 計時的長度，攔截 `threading.Timer` 收到的秒數來檢查，例如 100 秒、40 秒，不真的等待。
    - 另外用剩餘時間 20.2 秒的 context 跑一次真的計時，確認寫回與「之後回傳的結果不改任務」。
  - **驗證**：在 devcontainer 以 `-p test_extraction_deadline.py` 執行。修改程式之前，任務底下要記錄：開始前檢查與寫回失敗的測試都失敗。
  - 修改程式前的執行紀錄（2026-12-13，devcontainer，`-p test_extraction_deadline.py`）：4 個測試方法，`FAILED (failures=7)`，約 17 秒；每個卡住的測試最多等 5 秒就放行。
    - 開始前檢查：「Skip a job that a retry finds already settled or expired」的 4 列都失敗，失敗訊息是 `['https://blog.naver.com/user/1'] != []`，表示 worker 仍然開始擷取。4 列是：`completed`、`failed` 帶逾時結果、`processing` 但完成期限已過（現在 1281）、`processing` 且任務期限已過（現在 1400）。
    - 寫回失敗：
      - 「Mark the job failed before Lambda stops the extraction」與「Finish before the job deadline when it comes first」都失敗在「worker 沒有在時限內啟動背景計時器」。
      - 用真的計時器的測試失敗在「真的計時器沒有在時限內把任務標成失敗並保存 log」。
    - `test_extraction_flow.py` 改名後的 `test_skip_job_that_no_longer_exists` 也失敗：worker 仍然擷取（`[BLOG_URL] != []`），擷取替身也回報收到沒安排結果的網址。
- [x] 3.3 [after: 3.2] 依 design「worker 開始前先檢查任務，重試不會蓋掉已結束的任務」與「以背景計時在完成期限前寫回失敗」，在 `apps/backend/src/extraction/naver.py` 的 `handle_extraction_worker` 實作開始前檢查與背景計時：
  - **開始前檢查**：任務不存在、不是 `processing`，或完成期限已過時，不擷取、不寫任務文件，只保存 log。
  - **背景計時**：
    - 完成期限 = min(呼叫結束時間, 任務期限) − 20 秒。
    - 以 `threading.Timer` 在完成期限到時把任務寫回 `failed` 並保存 log。
    - 以一把鎖與「已寫回」旗標決定誰負責寫任務文件。
    - `finally` 一定取消計時器。
    - 這一步先不停止瀏覽器行程，那是 4.2 的工作。
  - **驗證**：3.2 的測試與 `test_extraction_flow.py` 全部通過。

## 4. 瀏覽器清理與資源紀錄

- [x] 4.1 [after: 1.2] 先寫測試，再改程式。新增 `apps/backend/tests/test_browser_cleanup.py`，驗證需求「Extraction worker leaves no browser files or processes behind」：
  - **涵蓋的情境**：
    - 「Close the browser on every path out of the extraction」：範例表每列一個 `subTest`，用假的 `sync_playwright` 直接呼叫 `download_images_from_naver_blog`。
    - 「Remove files and processes left by an earlier extraction」。
    - 「Stop no process outside Lambda」。
    - 「Report resources at the start and end of an extraction」：經由 `app.lambda_handler`，擷取替身照舊取代真的擷取。
  - **寫法**：
    - `/proc` 用暫存目錄做成的假目錄，停止行程的函式用替身，系統暫存目錄換成測試自己的暫存目錄，不碰真的行程與 `/tmp`。
    - 依 design「以 Playwright 替身驗證瀏覽器在每條路徑都會關閉」，同時檢查 driver 啟動當下的 `TMPDIR` 是專用目錄，結束後已還原。
  - **驗證**：在 devcontainer 以 `-p test_browser_cleanup.py` 執行。修改程式之前，任務底下要記錄：
    - 提早 return 的路徑沒有關閉瀏覽器
    - 新模組不存在時的失敗
  - 修改程式前的執行紀錄（2026-12-13，devcontainer，`-p test_browser_cleanup.py`）：4 個測試方法，`FAILED (failures=6, errors=3)`。
    - 「Close the browser on every path out of the extraction」的 6 個 subTest 都失敗：
      - 提早 return 與 `page.goto` 例外的 4 列（等待圖片超時、`closed` 錯誤、找不到圖片、`net::ERR_FAILED`）都是 `[0] != [1]`：瀏覽器沒有關閉。
      - 成功擷取 2 張那列的瀏覽器有關閉，失敗在 driver 啟動時的 `TMPDIR` 仍是原本的值，不是專用目錄。
      - 另加的「原本沒有 `TMPDIR`」子測試也一樣，失敗在 driver 啟動時的 `TMPDIR` 不是專用目錄。
    - 「Remove files and processes left by an earlier extraction」、「Stop no process outside Lambda」、「Report resources at the start and end of an extraction」：三個都在 `setUp` 出現 `ModuleNotFoundError: No module named 'extraction.browser_cleanup'`。
  - 為了在 worker 開始擷取時檢查狀態，`tests/flow_fakes.py` 的 `FakeExtraction` 多了通用掛勾 `before_call`。
- [x] 4.2 [after: 4.1, 3.3] 依 design 的三個決策實作：「瀏覽器暫存檔集中到專用目錄，開始前與結束後刪除」、「停止留下的瀏覽器行程，只在 Lambda 裡做」、「資源紀錄以 helper.log_event 印出」。
  - **新模組** `apps/backend/src/extraction/browser_cleanup.py`：刪除專用目錄、停止留下的行程（只在有 `AWS_LAMBDA_FUNCTION_NAME` 時）、量測暫存空間、印出 `extraction_resources`。
  - **`extraction/naver.py`**：
    - driver 啟動時把 `TMPDIR` 指向專用目錄，啟動後還原。
    - 瀏覽器在每條路徑都以 `finally` 關閉。
    - worker 在擷取前後各清理一次，背景計時到時也停止瀏覽器行程。
    - 清理與量測失敗只記 log，不影響任務結果。
  - **驗證**：
    - 4.1 與 3.2 的測試全部通過，`test_extraction_flow.py` 也通過。
    - `test_architecture_boundaries.py` 通過：打包服務的匯入鏈仍不含 `extraction`、`playwright`。

## 5. 文件與版號

- [x] 5.1 [after: 2.2, 3.3, 4.2] 更新 `apps/backend/CLAUDE.md`，讓文件和程式一致：
  - 一般任務文件的欄位多了 `expires_at`。
  - 狀態查詢與打包會把逾期的一般任務標成失敗。
  - 擷取 worker 的開始前檢查、背景計時、瀏覽器清理與 `extraction_resources` 紀錄。
  - `workers.dispatch` 會傳入 context。
  - **驗證**：內容檢查。`grep -n "expires_at\|extraction_resources\|dispatch" apps/backend/CLAUDE.md` 找得到上述幾處，說法和程式一致；字面的 `😀` 與 😀 出現次數和修改前相同。
- [x] 5.2 後端版號升為 2.1.6（patch）：在 `apps/backend` 執行 `uv version --bump patch`，`pyproject.toml` 與 `uv.lock` 都變成 `2.1.6`。
  - **驗證**：`grep -n '^version' apps/backend/pyproject.toml` 顯示 `2.1.6`；devcontainer 內 `-p test_build_config_versions.py` 通過。

## 6. 完整驗證

- [x] 6.1 [after: 2.2, 3.3, 4.2, 5.1, 5.2] 在 devcontainer 的 `apps/backend`（先 `export UV_PROJECT_ENVIRONMENT=$HOME/.venvs/naver-backend`）跑完整檢查：
  - **指令**：
    - `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests`
    - `uv run --no-sync ruff check .`
    - `uv run --no-sync ruff format --check .`
    - 在專案根目錄執行 `spectra coverage expire-and-clean-regular-extraction`
  - **驗證**：
    - 三個指令都以結束碼 0 結束。
    - `spectra coverage` 顯示每個新情境都有測試註記、0 個缺漏。
    - 依 design「不設定 EventInvokeConfig，不調高暫存空間」，`git diff --stat main -- infra` 沒有列出任何檔案。
    - 測試數量與結果記在這個任務底下。
  - **結果**（2026-12-13，devcontainer）：
    - unittest：`Ran 334 tests`、`OK`，結束碼 0。流程測試會在 stdout 印出 20 行 `extraction_resources`（worker 每次執行的 start／end 紀錄，量的是測試自己的暫存目錄），不是錯誤。
    - `ruff check .`：`All checks passed!`；`ruff format --check .`：`56 files already formatted`；結束碼都是 0。
    - `spectra coverage`：`annotated: 30, excluded: 0, missing: 0`，結束碼 0。
    - `git diff --stat main -- infra`：沒有輸出，`git status --short -- infra` 也沒有未提交的修改。

## 7. 部署後驗收

- [ ] 7.1 [after: 6.1] 合併前，以 Deploy Test workflow 把這個分支部署到測試環境，確認舊任務會結束、新任務照常完成：
  - **前置**：觸發 workflow 前先取得使用者同意。
  - **做法**：
    - 以 `naver-test-deployer` 從 `test-api-gateway` stack 的 Outputs 取得測試 API 位址，不印出 API ID。
    - 對 #98 的 4 個任務送 `status`。
    - 再送出一篇 #64 文章調查中曾成功的文章並輪詢到結束。
  - **驗證**：
    - 4 個任務都回 HTTP 500、`status: "failed"`，`result.errors` 是「照片擷取逾時，請重新提交文章。」。
    - 新文章的任務在 2 分鐘內變成 `completed`。
    - 結果記在這個任務底下。
- [ ] 7.2 [after: 7.1] 合併並由 Backend CD 把後端 2.1.6 部署到正式環境後，主對話確認部署結果，並以 `curl` 對正式 API 送出對照請求：
  - **部署**：`gh run list --workflow "Backend CD"` 中這次合併的 run 與部署正式環境的 job 都是 `success`；`backend-v2.1.6` release 存在，tag 指向合併 commit。
  - **網址**：只從 `apps/backend/.env` 讀 `API_GATEWAY_ID` 與 `AWS_REGION` 組出網址，輸出時不印出 API ID，也不讀取 `.env` 裡的 AWS 金鑰。
  - **對照請求**：
    - `{"action": "download"}` 回 HTTP 400「缺少 blog_url 參數」。
    - `{"action": "zip"}` 回 HTTP 400「未知的 action: zip」。
    - 送出 7.1 用過的文章並輪詢，任務變成 `completed`。
  - **驗證**：上述結果與時間記在這個任務底下。
- [ ] 7.3 [after: 7.2] 使用者同意並暫時啟用 `naver-prod-deployer` 後，以 `aws logs filter-log-events` 篩選正式環境照片函式日誌裡的 `extraction_resources`，確認 7.2 那次擷取有 `start` 與 `end` 兩行：
  - **驗證**：
    - 記下兩行的 `removed_bytes`、`stopped_processes`、`tmp_used_bytes` 與 `largest_tmp_entries`。
    - 如果 `end` 那一行的 `tmp_used_bytes` 明顯高於 `start`，或 `largest_tmp_entries` 有專用目錄以外的瀏覽器檔案，另開 issue 記錄。
    - 使用者不同意時，記下「未查」，這個任務仍算完成。
