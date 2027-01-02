<!--
需求名稱：讀寫照片 bucket 的函式沒有設定 bucket 名稱時不啟動
所有工作放在同一個分支與同一個 PR；後端的測試、lint 與格式檢查在 Dev Container 執行，docker 指令在主機執行。
-->

## 1. 缺少 bucket 名稱時直接失敗

- [x] 1.1 完成需求「讀寫照片 bucket 的函式沒有設定 bucket 名稱時不啟動」：依 design「缺少 bucket 名稱時在載入模組時就失敗」與「空字串視同沒有設定」，`storage.s3` 在建立 S3 client 之前讀取 `S3_BUCKET_NAME`，沒有設定或是空字串就拋出 `RuntimeError("S3_BUCKET_NAME 未設定")`，程式裡不再有預設的 bucket 名稱；有值時 `BUCKET_NAME` 等於那個值，其他函式不改。先依 design「以新的 Python 行程測試載入失敗」新增 `apps/backend/tests/test_s3_bucket_name.py`，涵蓋 spec 的三個情境（範例表的四列逐列寫死），並加上 `spectra-scenario` 標記；子行程的環境變數與 `boto3.client` 的替身照 design 的說明設定。驗證：修改程式之前，「沒有設定 bucket 名稱時服務不啟動」的四列都失敗；修改之後整個測試檔通過。
- [x] 1.2 [after: 1.1] 每個後端測試模組單獨執行時都能載入，不依賴其他模組先設定 `S3_BUCKET_NAME`：`test_packaging_error_codes.py` 會經 `packager.error_codes` 載入 `storage`，改成先匯入 `flow_wiring`（寫法比照 `test_article_page.py`），並更新它說明匯入方式的註解。驗證：在 Dev Container 移除 `S3_BUCKET_NAME` 後，以獨立的行程逐一執行 `apps/backend/tests` 的每個 `test_*.py`，全部通過（`test_extraction_in_chromium.py` 沒有設定 `REAL_BROWSER_TESTS` 時略過，屬於正常）；修改這個檔案之前，`test_packaging_error_codes` 單獨執行會以「S3_BUCKET_NAME 未設定」失敗。
- [x] 1.3 [after: 1.1] 測試與註解不再提到已經不存在的預設名稱：`flow_fakes.expected_bucket_name()` 只回傳環境變數的值，刪除 `DEFAULT_BUCKET_NAME`；`flow_wiring.py`、`test_packaging_flow.py`、`test_extraction_flow.py` 與 `test_architecture_boundaries.py` 的說明改成現在的行為（照片函式若載入 `storage`，會因為沒有這個變數而無法啟動）。bucket 的斷言照舊檢查所有 S3 呼叫都用測試名稱。驗證：`git grep -n "naver-blog-download-jobs" -- apps/backend` 沒有結果；`git grep -n "預設名稱\|預設規則" -- apps/backend/tests` 的結果沒有一項在說 bucket；`test_packaging_flow`、`test_extraction_flow` 與 `test_architecture_boundaries` 三個測試模組通過。
- [x] 1.4 `storage/keys.py` 的模組說明只列出現在真的寫了 `jobs/`、`packages/` 前綴的其他地方：`infra/photo-resources.yaml` 的 IAM 權限與 `infra/platform/photo-storage.yaml` 的生命週期規則；移除已刪除的 `apps/backend-go/job_store.go` 與沒有 S3 權限的 `infra/ai-parser.yaml`。驗證：內容檢查，並以 `grep -nE "s3:" infra/ai-parser.yaml` 與 `grep -nE '"(jobs|packages)/' apps/backend-go/*.go`（排除測試檔）確認 Go 與它的模板都沒有使用這兩個前綴。

## 2. 文件與版號

- [x] 2.1 [after: 1.1] 維運與開發的人能從文件知道漏設 `S3_BUCKET_NAME` 時會發生什麼：`apps/backend/README.md`、`apps/backend/docs/README_en-US.md` 與 `infra/README.md` 在列出 `JOB_SERVICE_FUNCTION_NAME`、`EXTRACTION_FUNCTION_NAME` 的段落加上 `S3_BUCKET_NAME`，寫明只有任務服務與打包服務有、值由模板匯入，以及沒有設定或是空字串時函式無法啟動、不讀寫任何 bucket。兩份後端 README 另外說明後端不會自動讀 `.env`，在本機執行要自己匯出變數。`infra/README.md` 另外寫明三件事：同步與非同步呼叫看到的結果不同，已認領任務的結果會遺失；這種失敗不會印 `job_result_failed`，要看日誌裡的「S3_BUCKET_NAME 未設定」以及 `Errors`、`AsyncEventsDropped` 指標；變數被手動刪掉時重新部署不會恢復，要設回部署中模板的值並以漂移偵測確認。未實測的部分照 repo 慣例標明「推論，未實測」。驗證：內容檢查，中文與英文兩份 README 的說明一致。
- [x] 2.2 [after: 1.1] 依 design「版號用 patch」，在 `apps/backend` 執行 `uv version --bump patch`，後端版號成為 3.2.3（實作時 `main` 若已是更新的版號，依根目錄 `AGENTS.md` 的規則重新決定）。驗證：`pyproject.toml` 與 `uv.lock` 的版號相同，`uv sync --locked` 成功。

## 3. 驗證與上線

- [x] 3.1 [after: 1.1, 1.2, 1.3, 1.4, 2.1, 2.2] 後端完整檢查通過：在 Dev Container 執行 `apps/backend/CLAUDE.md`「驗證」一節的單元測試、`ruff check` 與 `ruff format --check`。驗證：三個指令都成功，並記錄測試數量與執行時間。
- [x] 3.2 [after: 1.1, 1.4, 2.2] 實際的部署映像符合 spec：在主機以 `apps/backend/Dockerfile` 建出映像，用映像裡的 Python 載入三個入口。驗證：`job_service_app` 與 `packager_app` 在沒有 `S3_BUCKET_NAME` 時失敗並印出「S3_BUCKET_NAME 未設定」，設定 `example-photo-bucket` 時成功；`app` 在沒有這個變數時成功。
- [x] 3.3 合併不會讓正式環境停擺：以唯讀身分 `naver-readonly` 查詢 `prod-photo-resources-python-jobs` 與 `prod-photo-resources-python-packager` 的 `S3_BUCKET_NAME`，只讀這一個變數。登入過期時請帳戶擁有者授權。驗證：兩支函式的值都等於 `infra/params/prod-photo-storage.json` 的 bucket 名稱；任何一支缺少時停下來回報，先恢復設定，不合併。
- [x] 3.4 [after: 3.1, 3.2, 3.3] PR 合併並由 Backend CD 部署後，正式環境照常運作。驗證：CD 成功並建立 tag `backend-v3.2.3`；在正式網站完成一次一般任務的照片擷取與打包下載；任務服務與打包服務的日誌群組在部署之後沒有「S3_BUCKET_NAME 未設定」。

3.3 與 3.4 的結果（2027-01-02）：

- 合併前以 `naver-readonly` 查詢，兩支正式函式的 `S3_BUCKET_NAME` 都和 `infra/params/prod-photo-storage.json` 相同。
- Backend CD 成功，tag `backend-v3.2.3` 已建立。
- 在正式網站以一般任務擷取一篇公開文章，得到 23 張照片；打包完成，從正式 API 取得的下載連結下載 ZIP，約 83 MB，完整性檢查通過，內含 23 個檔案。
- 部署之後兩支服務都有新的執行環境啟動（任務服務 1 次、打包服務 2 次），日誌沒有「S3_BUCKET_NAME 未設定」，也沒有其他函式錯誤。
