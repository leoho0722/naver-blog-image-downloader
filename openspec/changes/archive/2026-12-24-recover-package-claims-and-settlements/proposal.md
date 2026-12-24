## Problem

打包服務在 S3 出錯或回應遺失時，有幾種情況會得到錯的結果，或讓使用者白等到期限（#208、#197、PR #193 的建議）：

1. **打包或任務文件在讀取之後被刪除**：狀態查詢以函式錯誤結束，應該回 404；打包 worker 多印一行錯誤代碼 1000 的 `package_failed`；任務服務的認領、狀態查詢與重送也都是函式錯誤。
2. **認領時 S3 短暫出錯**：Lambda 約 1 分鐘後才重試，打包期限只有 180 秒，可能來不及。認領其實已經寫入、只是沒收到回應時更糟：重試得到「已被認領」，這個打包沒有人做，使用者等到逾時才看到失敗。保存結果時遇到同樣的錯誤，已經上傳好的打包會被存成失敗，或已完成的打包多印一行失敗。
3. **request id 不是字串**：這個值只是紀錄，卻會讓整次打包失敗。
4. **逾時失敗的紀錄會漏**：收斂的寫入成功、回應遺失時，沒有 `package_failed`，查日誌算出來的失敗數會少。
5. **關閉 ZIP 的錯誤蓋掉真正的原因**，存成錯的錯誤代碼。
6. **被中止的打包把 ZIP 留在 `/tmp`**：Lambda 重用執行環境時不會清空 `/tmp`，留下的 ZIP 最大接近 2 GB，之後同一個環境的打包可能因空間不足而失敗。

另外有兩處文字或測試要修正（#111、#120）：「解析紀錄得到原值」有一個例外沒有寫；打包服務「只保留這次呼叫的紀錄」的測試在 log 是空的時也會通過。

## Root Cause

- `write_json_if_match` 只把 HTTP 409 與 412 當成條件衝突。物件不存在時 S3 回的是 404 `NoSuchKey`，被當成其他錯誤往外拋。
- 打包 worker 認領與保存結果時沒有自己的重試，也沒有辦法讓下一次執行認出「這是我寫的認領」。
- `claim_package` 對 request id 做型別檢查，worker 沒有先把不合格的值換掉。
- 收斂寫入的內容和別人寫的完全相同，重讀時認不出是不是自己寫的，所以選擇不印。
- `StoredZipWriter.__exit__` 直接關檔，關檔的例外取代了原本的例外。
- 清理暫存目錄只靠 `TemporaryDirectory`，行程被中止時不會執行。

## Proposed Solution

- **文件消失**：讀取之後物件被刪除（`NoSuchKey`）當成條件衝突，重新讀取後照「不存在」處理。打包與任務共用同一個儲存函式，一次修好。
- **認領**：出錯時以同一個認領代號再認領一次。第一次其實已寫入時，第二次認得出自己的代號，直接開始打包。
- **保存結果**：出錯時以同一個認領代號、狀態與結果再保存一次。第一次其實已寫入時，第二次認得出是自己寫的。
- **request id**：不是字串時記成 `null`。
- **收斂代號**：收斂時多寫一個 `settlement_token`，重讀時認得出是自己寫的，補印那一行。API 回應不帶這個欄位。
- **關閉 ZIP**：已經有錯誤時，關閉再失敗只記進 log。
- **`/tmp`**：在 Lambda 裡，打包開始前先刪掉之前留下的 `pkg_*` 目錄。
- **spec 與測試**：寫清楚代理字元的例外；加強打包服務的 log 測試。

第 2 項與第 4 項是大幅降低機率，不是完全解決：

- 第一次認領已經寫入、第二次認領又出錯時，Lambda 的重試仍會得到「已被認領」，打包由期限收斂成失敗。
- 保存結果兩次都出錯、但其實已經寫入時，會多印一行錯誤代碼 1000 的 `package_failed`。
- 收斂的寫入已生效、但這次呼叫沒有再讀到它時（以錯誤結束，或剛好發生在第三次寫入），不會有那一行。

所以日誌算出來的失敗數可能偏多也可能偏少，確切數量以打包文件為準，文件會寫明。

使用者看得到的回應碼與訊息都沒有新增或改變。唯一的例外是保存的打包文件是空的 `{}` 時，狀態查詢從 404 變成函式錯誤；正常流程不會寫出這種文件。

**版號**：後端 patch（`3.2.0` → `3.2.1`），和 change `clean-up-extraction-edge-cases`、`tighten-job-service-inputs` 在同一個 PR，只升一次。

## Success Criteria

- 後端全部單元測試通過；行為有改變的新測試在修改程式之前失敗、之後通過。
- `spectra validate` 通過。
- 部署後在正式環境提交一次打包，正常完成；日誌沒有新的錯誤。

## Impact

- Affected specs: backend-image-packaging, backend-job-service
- Affected code:
  - Modified: apps/backend/src/storage/s3.py, apps/backend/src/packager/worker.py, apps/backend/src/packager/service.py, apps/backend/src/packager/repository.py, apps/backend/src/packager/archive.py, apps/backend/src/packager/error_codes.py, apps/backend/src/jobs/repository.py, apps/backend/src/jobs/service.py, apps/backend/src/helper.py, apps/backend/tests/test_package_deadline.py, apps/backend/tests/test_packager_service.py, apps/backend/tests/test_packaging_flow.py, apps/backend/tests/test_job_service_writes.py, apps/backend/tests/test_job_service_packaging.py, apps/backend/tests/test_archive.py, apps/backend/tests/test_invocation_log_scope.py, apps/backend/tests/test_helper_log_event.py, apps/backend/CLAUDE.md, infra/README.md, apps/backend/pyproject.toml, apps/backend/uv.lock
  - New: none
  - Removed: none
- 部署：Backend CD（`backend-v3.2.1`）。CloudFormation 模板與其他元件不變。
- 關聯 issue：#208、#197、#111、#120。
