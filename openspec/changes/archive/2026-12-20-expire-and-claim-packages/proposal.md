## Problem

打包服務函式（`<stack>-python-packager`，記憶體 2048 MB、執行時限 120 秒）在打包途中被 Lambda 直接停掉時，打包永遠停在 `processing`（#195）：

- **怎麼發生**：撞到 120 秒的執行時限（Naver 圖片主機很慢時），或記憶體用完、執行環境當掉。Lambda 直接結束這次呼叫，`packager.worker.handle_package_worker` 最外層的 `except` 與 `finally` 都不會執行。
- **使用者看到的**：打包文件停在 `processing`，沒有 `package_failed`，也沒有錯誤代碼。Web 輪詢 200 次、每次 3 秒，約 10 分鐘後才顯示「打包逾時」，看不到白話訊息。
- **Lambda 的重試**：模板沒有設定 `EventInvokeConfig`，非同步事件被停掉後預設再重試兩次（AWS 文件：約 1 分鐘與 2 分鐘後）。每次重試都從頭下載、重寫 ZIP，很可能再被停掉。
- **重現**：在測試環境暫時把打包服務函式的執行時限調到比打包所需時間短（例如 3 秒），打包 111 張的 AI 任務（2026-12-19 實測需約 6 秒）。

2026-12-19 的測試環境實測（change `stream-package-zip-and-ci-followups` 的 tasks 5.2，實測）：約 2 GB（666 張）的打包 49.4 秒完成，以這次的速度（約 40 MB/秒）推算 120 秒內約能處理 4.8 GB（推算），所以正常情況下 2 GiB 的暫存空間會先到上限，只有圖片主機很慢時才會撞到時限。

### #194 的量測結論：記憶體不需要改程式

#194 記錄同一次實測的 Lambda Max Memory Used：23 張 280 MB、111 張 602 MB、666 張（約 2 GB）2037 MB，貼近 2048 MB，但當時沒有量 Python 行程本身用了多少。這次在本機容器量測（2026-12-20，實測）：

- **量測方式**：用 devcontainer 映像（Python 3.12，aarch64；Lambda 的打包服務函式是 x86_64）開 `--memory 2g --memory-swap 2g` 的容器（和 Lambda 一樣沒有 swap），每種大小各開一個新容器，cgroup 的最高用量才不會混進別的程式。走實際的打包路徑：`packager_app.lambda_handler` → 打包 worker → 每批 8 張下載 → 寫進 `/tmp` 的 ZIP → 真的 boto3 `upload_file`。換成替身的只有三處：圖片主機（每張 3,000,000 bytes 的隨機位元組，整體約 60 MB/s）、任務服務、S3（本機替身，只計數不保存 ZIP）。量測腳本放在暫存目錄，不進 repo；量測方法與數字寫進 #194 的結案留言，不依賴暫存目錄。

| 打包大小 | 張數 | ZIP 大小（bytes） | Python 行程 `VmHWM` | `ru_maxrss` | 容器 cgroup 最高用量（`memory.peak`） | 對照：Lambda Max Memory Used |
| --- | --- | --- | --- | --- | --- | --- |
| 約 84 MB | 28 | 84,003,046 | 132.4 MiB | 132.4 MiB | 225.2 MiB | 280 MB（23 張，82,896,875 bytes） |
| 約 330 MB | 110 | 330,011,902 | 194.9 MiB | 194.9 MiB | 499.4 MiB | 602 MB（111 張） |
| 約 2 GB | 660 | 1,980,071,302 | 362.7 MiB | 362.7 MiB | 2012.2 MiB | 2037 MB（666 張） |

- **2037 MB 主要是頁面快取**：約 2 GB 那次 cgroup 最高用量的組成是行程的匿名記憶體 117 MiB 加頁面快取（寫進 `/tmp` 的 ZIP）1,893 MiB；Python 行程本身最高 362.7 MiB，約是 2048 MiB 的 18%。頁面快取可以回收：同樣約 2 GB 的打包放在只有 1 GiB 的容器裡也完成了（`memory.peak` 1024.0 MiB 等於上限，`memory.events` 的 `max` 9,798 次、`oom_kill` 0）；不限下載速度時 2 GiB 的容器碰到上限 10 次，同樣沒有被停掉。所以 Lambda 回報的數字貼近上限，是頁面快取把記憶體填滿的結果，不代表快要用完。
- **會隨 ZIP 大小增加的部分**：
  - 頁面快取：約等於 ZIP 大小（1 比 1），是最主要的部分，可回收。
  - Python 行程：httpx 的 `Response` 和它的 `BoundAsyncStream` 互相參照，每張圖片的內容（約 3 MB）要等 Python 的循環垃圾回收才釋放，所以行程最高水位隨張數慢慢上升（132 → 195 → 363 MiB，增加的幅度遞減）。對照實驗：每批結束後手動回收，約 2 GB 的行程最高水位降到 97.7 MiB；固定 glibc 的 mmap 門檻則沒有變化（366.9 MiB），排除記憶體碎片。
  - 不隨大小增加的部分：匯入套件後約 53 MiB；一批最多 8 張的內容（約 24 MB）加上組合下載片段時的暫時複本；ZIP 寫入物件只保留每個項目的檔頭資訊，內容直接寫進檔案。
- **結論**：Python 行程離上限還很遠，頁面快取不會讓函式被停掉，#194 不改程式，在這個 change 的 PR 合併後以這份量測結論留言並關閉。每批手動回收這次不採用（使用者 2026-12-20 確認），只寫進 #194 的留言。記憶體真的用完時被停掉的情況，由這次的收斂機制一併處理。

## Root Cause

- **打包文件沒有期限，也沒有人負責收斂**：任務有 `expires_at` 與逾期收斂（`jobs.service`），打包文件只有 `created_at`。失敗只能由 worker 自己寫入，worker 被停掉時沒有任何地方會把打包改成失敗。
- **worker 不知道自己是不是重試**：worker 每次都從頭執行，不檢查打包是不是已經有人處理過。change `move-package-logs-to-packages` 的 Non-Goals 記過「不在打包 worker 開始時加上『打包已結束就略過』的檢查。這能讓 Lambda 重試變得無害，但改的是重試的整體行為，超出這次範圍」，這一項一直沒做。
- **worker 的寫入不是條件寫入**：`packager.repository.update_package` 讀出整份文件、改完整份寫回，不比對 ETag，加上收斂之後，晚到的結果可能蓋掉已收斂的失敗。

## Proposed Solution

比照任務的期限與認領（`photo-jobs` 的「Each photo job runs its extraction at most once」、`jobs.service` 的逾期收斂與 `claim`）：

1. **打包文件加上期限**：新建立的打包文件多存 `expires_at`，等於 `created_at` 加 180 秒（執行時限 120 秒加 60 秒的餘裕）。
2. **狀態查詢收斂逾期的打包**：`GET /api/packages/{package_id}` 讀到 `processing` 而且已到期限的打包時，以 ETag 條件寫入 `failed`，訊息是既有的固定句加新的錯誤代碼 `1004`（`打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`），並印一行 `package_failed`。worker 被停掉、事件遺失、重試用完，最後都會由這裡收斂。
3. **worker 開始時先認領**：每次執行產生一個新的認領代號，在 worker 的錯誤處理之外，以條件寫入記到打包文件。打包已經被別的代號認領、已經不是 `processing`、或已過期限時，不下載、不寫 ZIP，只印一行略過紀錄；被停掉之後的 Lambda 重試、重複送達的事件，都會在這裡結束，不會再從頭下載。認領代號已經是自己的（同一次寫入被 SDK 重送）就照常繼續；讀寫打包文件遇到 S3 的其他錯誤時，讓這次呼叫以錯誤結束，交給 Lambda 重試。
4. **worker 的結果以條件寫入**：只有打包仍是 `processing`、由這次執行認領、還沒到期限時才寫入結果；同一次寫入已經生效的算成功，其他情況不覆蓋，印一行 `package_result_ignored`。

這樣移除了根本原因：期限與收斂讓每個打包最晚在期限後的第一次查詢就有結果，認領讓重試不再重做打包，條件寫入讓兩者不會互相覆蓋。這次不設定 `EventInvokeConfig`（所有非同步呼叫的函式之後在 #203 統一設定）、不在 worker 裡依剩餘時間提早結束，比較與理由見 design；使用者已於 2026-12-20 確認期限 180 秒與這兩項取捨。

版號：改變打包的對外行為（新的失敗訊息與狀態收斂），後端以合併前 `main` 的版號升 minor（3.0.8 → 3.1.0；開 PR 時是 3.0.7，#205 先合併後改以 3.0.8 為基準）。Web 不用改：它原樣顯示失敗打包的 `error`。

## Success Criteria

- `apps/backend` 的完整 unittest 與 `ruff check`、`ruff format --check` 在 devcontainer 通過；新增的測試涵蓋 delta spec 的每個情境：建立時寫入 `expires_at`、狀態查詢收斂逾期打包（含條件寫入連續被搶先）、認領與五種略過、同一個認領代號的認領與結果、認領時 S3 出錯交給 Lambda 重試、晚到的結果不覆蓋、沒有整數期限的打包照常處理、錯誤代碼 `1004` 的意思。
- `infra/contract` 的測試確認打包的期限比打包服務函式的 `Timeout` 至少長 60 秒（兩個環境）。
- 測試環境驗收（apply 階段，部署或修改任何測試資源前先徵求使用者同意）：
  - 一般任務 23 張與 AI 任務 111 張照常打包完成；打包文件有 `expires_at`（等於 `created_at` 加 180）與認領欄位，記錄 `worker_claimed_at` 減 `created_at`（非同步事件排隊的時間）。
  - 暫時把測試環境打包服務函式的執行時限調短，讓打包被停掉：Lambda 的重試印出 `package_worker_skipped`（`already_claimed`）且沒有下載；期限後 `GET /api/packages/{package_id}` 回 HTTP 500 與 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`，日誌群組有剛好一行 `error_code` 為 1004 的 `package_failed`；結束後把執行時限改回 120 秒。
- 正式確認（合併後）：Backend CD 部署 `backend-v<新版號>`（目前預期 3.1.0），徵求使用者同意後正式送一篇一般任務與一篇 AI 任務各打包一次，打包完成，以這兩個 `package_id` 查日誌群組沒有 `package_failed`。
- #194 在 PR 合併後以量測方法與結論留言並關閉；#195 在正式確認後關閉。
- `spectra validate expire-and-claim-packages` 通過。

## Impact

- Affected specs: `backend-image-packaging`
- Affected code:
  - Modified:
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend/src/packager/error_codes.py
    - apps/backend/src/packager/repository.py
    - apps/backend/src/packager/service.py
    - apps/backend/src/packager/worker.py
    - apps/backend/src/routes/packages.py（只改 `_handle_package_status` 的 docstring：狀態查詢可能寫入打包文件）
    - apps/backend/tests/test_packaging_error_codes.py
    - apps/backend/tests/test_packager_service.py
    - apps/backend/tests/test_packaging_flow.py
    - apps/backend/tests/test_regular_job_expiry.py
    - apps/backend/tests/test_ai_packaging.py
    - apps/backend/CLAUDE.md
    - infra/photo-resources.yaml（只改 `PackagerFunction` 的註解，屬性不變）
    - infra/contract/shared/doc.go（說明新測試會讀 Python 原始碼）
  - New:
    - apps/backend/tests/test_package_deadline.py
    - infra/contract/shared/package_lifetime_test.go
  - Removed: 無
