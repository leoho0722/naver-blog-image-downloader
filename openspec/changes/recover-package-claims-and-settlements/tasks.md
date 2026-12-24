## 1. 文件在讀取之後消失

- [x] 1.1 實作 `backend-job-service` 的需求「任務文件在讀取之後消失時重新判斷」，依設計「只有 NoSuchKey 算文件消失，不看 HTTP 404」：
  - 條件寫入遇到 `NoSuchKey` 時重新讀取再判斷；`NoSuchBucket` 照舊往外拋。
  - 打包的三條路徑也一起生效：「收斂時打包已被刪除」、「認領時打包已被刪除」、「保存結果時打包已被刪除」。
  - 先寫測試（`test_job_service_writes.py`、`test_package_deadline.py`、`test_packager_service.py`），涵蓋兩個情境、範例表每一列與上面三個打包情境，標上 `# spectra-scenario:`。
  - `ConditionalWriteConflict`、`write_json_if_match`，`packager/repository.py` 與 `jobs/repository.py`，以及 `jobs/service.py` 的 `_retry_on_conflict` 與 `_replay_submission` 的說明寫明：讀取之後物件已被刪除也算衝突。
  - 驗證：新測試在修改之前失敗、之後通過；`NoSuchBucket` 照舊往外拋的案例前後都通過。

## 2. 認領與收斂

- [x] 2.1 [after: 1.1] 修改既有需求「Packages settle to failed after their deadline」的狀態查詢，依設計「收斂時寫入 settlement_token，讀到自己的代號就視為成功」與「空的打包文件讓狀態查詢以錯誤結束」：
  - 收斂的回應遺失時補印一行，別人先收斂時不重複印，API 回應不帶 `settlement_token`。
  - `_settle_expired_package` 的說明改成四個欄位，並寫明仍會漏印的兩種情況；`DEADLINE_EXCEEDED` 的註解只說它什麼時候用。
  - 測試涵蓋新的情境「收斂的回應遺失時仍印一行」與「別人先收斂時不重複印」；既有測試補上收斂代號，另加保存內容是 `{}` 時不回 404 的案例。
  - 驗證：`test_package_deadline` 與 `test_packager_service` 通過。
- [x] 2.2 [after: 2.1] 修改既有需求「Each package runs its worker at most once」，依設計「認領出錯時以同一個代號再認領一次，不分例外種類」：
  - 認領出錯時再認領一次；request id 不是字串時記成 `null`；認得出自己收斂的打包。`handle_package_worker` 與認領處的說明一起改。
  - 測試涵蓋「第一次認領出錯，再認領一次就成功」、「認領時收斂的回應遺失仍印一行」、「request id 不是字串時照常打包」的每一列，以及修改後的「Let Lambda retry when the claim cannot reach S3」。
  - 驗證：同 2.1。
- [x] 2.3 [after: 2.2] 修改既有需求「The package worker stores its outcome only while it holds the package」，依設計「保存結果出錯時以同一組內容再保存一次」：
  - `_store_outcome` 遇到例外時以相同的內容再保存一次，又出錯才往外拋，debug 訊息只放例外的類別名稱。它和 `store_worker_result` 的說明寫明由誰再試。
  - 保存結果時認得出自己收斂的打包，補印一行，結果是 `deadline_passed`。`PackageResultOutcome`、`store_worker_result`、`_store_outcome` 與 `handle_package_worker` 提到例外情況的說明，縮小成仍會漏印的兩種。
  - 測試涵蓋「worker 收斂的回應遺失時仍印一行」、「第一次保存出錯，再保存一次就成功」的每一列（從 worker 的入口執行），以及「每次保存都出錯時以錯誤結束」。
  - 驗證：同 2.1。

## 3. ZIP 與暫存目錄

- [x] 3.1 實作需求「打包的錯誤代碼依先發生的錯誤決定」，依設計「區塊已經失敗時，關閉 ZIP 的錯誤只記進 log」：
  - 測試（`test_archive.py` 與 `test_packaging_flow.py`）涵蓋範例表每一列。
  - 驗證：寫入與關閉都出錯的那一列在修改之前失敗、之後通過；另外兩列的行為沒有改變，前後都通過。
- [x] 3.2 [after: 2.3, 3.1] 實作需求「打包開始前清掉之前留下的暫存目錄」，依設計「只在 Lambda 裡清理 pkg_ 開頭的目錄」：
  - 測試以自己的暫存目錄執行，涵蓋範例表每一列，不碰真正的 `/tmp`。
  - 驗證：應該被清掉的那幾列在修改之前失敗、之後通過；應該留著的列前後都通過；`test_architecture_boundaries` 通過。

## 4. 紀錄

- [x] 4.1 修改既有需求「Async worker dispatch supports package type」的紀錄規則：`helper.log_event` 的說明寫明高位代理字元緊接著低位代理字元時，解析後會合成一個字元；`test_helper_log_event.py` 加一個測試固定這個例外。程式行為不變。
  - 驗證：`test_helper_log_event` 與 `test_workers` 通過。
- [x] 4.2 [after: 3.2] 修改既有需求「The packaging service keeps collected log entries only for the current invocation」的測試，依設計「打包服務的 log 測試比較筆數並涵蓋每一種事件」：
  - 測試涵蓋改寫後的「Do not carry entries across invocations」與新的「Drop entries recorded before the invocation」的每一列。
  - 驗證：把 `packager_app.py` 暫時改成只有 HTTP 事件才清空 log，新測試失敗；改回來後通過。

## 5. 文件、版號與整體驗證

- [x] 5.1 [after: 4.1, 4.2] 文件和行為一致：
  - `infra/README.md`「失敗的打包數與原因」寫明日誌的數量可能偏多也可能偏少，確切數量以打包文件為準，並列出會漏印 1004 的兩種情況與會多印 1000 的一種情況。
  - `apps/backend/CLAUDE.md` 的期限規則提到打包服務，並寫明以判斷當下的時間為準；`store_worker_result` 的說明用同樣的說法。
  - 驗證：在 `apps/backend`、`infra` 搜尋「期限之後不會出現」「交給 Lambda 重試」「讓 Lambda 重試」「極少數情況」「NOT_PROCESSING」「三個欄位」「#208」，剩下的每一處都仍然正確。
- [x] 5.2 [after: 5.1] 後端版號是 3.2.1（同一個 PR 只升一次），整體驗證通過：
  - 先執行 `git fetch origin --tags`：`origin/main` 的版號已經有 tag 才以 `uv version --bump patch` 升版，還沒有 tag 時沿用同一個版號；`uv.lock` 一起更新。
  - 驗證：Dev Container 內後端全部單元測試、`ruff check` 與 `ruff format --check` 通過；`spectra validate` 通過。

## 封存時的提醒（不是這次 apply 的任務）

- 封存會以這次的清單覆蓋被修改需求的 `@trace`：提交之前和 `main` 原本的清單取聯集，去掉已經不存在的路徑。
- 封存會拿掉主 spec 檔尾的換行：最後一次封存之後，替 `openspec/specs/*/spec.md` 缺檔尾換行的各補一個。
