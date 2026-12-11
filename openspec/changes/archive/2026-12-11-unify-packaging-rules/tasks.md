## 1. 啟用前確認圖片主機（測試環境，PR 1 之前）

- [x] 1.1 依 design 決策「啟用前先調查真實文章的圖片主機」，在測試環境調查一般擷取產生的圖片主機。文章要 12 篇以上擷取完成、來自 12 個以上不同部落格的公開文章：2026-12-10 經擁有者同意，由實作者從 Naver 部落格搜尋挑選、擁有者確認清單；擁有者已授權以 `naver-test-deployer` 讀取測試 stack 的輸出、呼叫測試 API。
  - 做法：以目前部署的程式對每篇文章送出 `download`、輪詢 `status` 到 `completed`，記錄每個 `image_urls` 的 scheme 與主機；再從本機對每個網址發出不跟隨轉址的 GET，逐跳記錄狀態碼與 `Location` 的主機，最多 5 跳。
  - 驗證：結果表列出每篇文章的照片數、各主機的網址數與轉址次數分布，記在這個任務底下與 PR 1 說明。通過條件是：
    - 全部 HTTPS。
    - Naver 的圖片主機（網域結尾是 `pstatic.net`、`naver.net` 或 `naver.com`）都在 `postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net` 與 `blogfiles.pstatic.net` 之內。
    - 沒有照片需要 4 次以上轉址。
    - 部落客嵌入的外部網站圖片依 design 決策「部落客嵌入的外部網站圖片依設計擋下」不算不通過，只在結果表列出主機與張數。
  - 不符合時：任務維持未完成，回報後以 `/spectra-ingest` 決定是否擴充清單。
  - 第一輪紀錄（2026-12-10，不是完成紀錄）：
    - 送出 14 篇、來自 14 個部落格，11 篇擷取完成、共 302 張照片。2 篇超過 10 分鐘仍是 `processing`，1 篇因「等待圖片元素超時」失敗。
    - 302 個網址都是 HTTPS、都不轉址，直接回 200。
    - 主機：`postfiles.pstatic.net` 299 張，`blogfiles.pstatic.net` 3 張（都在 `danharutravel/224192039897`）。
    - `blogfiles.pstatic.net` 原本不在通過條件裡，依 design 決策「核准清單加入 blogfiles.pstatic.net」加入。
  - 補跑紀錄（2026-12-10，不是完成紀錄）：
    - 補送 5 篇、來自 5 個新部落格，3 篇擷取完成；2 篇超過 4 分鐘仍是 `processing`。
    - 合計擷取完成 14 篇、來自 14 個部落格，共 379 張照片，都是 HTTPS、都不轉址。
    - 主機：`postfiles.pstatic.net` 375 張，`blogfiles.pstatic.net` 3 張，`www.revu.net` 1 張（`basketchild/224446782792` 開頭的業配聲明圖，依 design 決策「部落客嵌入的外部網站圖片依設計擋下」處理）。

  - 結果表（2026-12-10，測試環境、當時部署的程式；轉址次數由本機逐跳實測）：

    | 文章 | 擷取結果 | 照片數 | 主機（網址數） | 轉址次數 |
    | --- | --- | --- | --- | --- |
    | `b_melda/224502579003` | 完成 | 111 | `postfiles.pstatic.net` 111 | 0 次 111 張 |
    | `14bogang/224508317507` | 超過 4 分鐘仍在處理 | — | — | — |
    | `0813dcba/224510344165` | 完成 | 23 | `postfiles.pstatic.net` 23 | 0 次 23 張 |
    | `11hunlove/224504144368` | 完成 | 13 | `postfiles.pstatic.net` 13 | 0 次 13 張 |
    | `cowls1041/224511597720` | 失敗（等待圖片元素超時） | — | — | — |
    | `arium_log/224501487613` | 超過 4 分鐘仍在處理 | — | — | — |
    | `agrippa0603/224502345639` | 完成 | 4 | `postfiles.pstatic.net` 4 | 0 次 4 張 |
    | `danharutravel/224192039897` | 完成 | 14 | `postfiles.pstatic.net` 11、`blogfiles.pstatic.net` 3 | 0 次 14 張 |
    | `cookingsunny512/224500634773` | 完成 | 31 | `postfiles.pstatic.net` 31 | 0 次 31 張 |
    | `anndam/224495185153` | 完成 | 31 | `postfiles.pstatic.net` 31 | 0 次 31 張 |
    | `cook_happy/224428360045` | 完成 | 40 | `postfiles.pstatic.net` 40 | 0 次 40 張 |
    | `20aug19/224508147330` | 完成 | 10 | `postfiles.pstatic.net` 10 | 0 次 10 張 |
    | `chae_3s/224504225370` | 完成 | 17 | `postfiles.pstatic.net` 17 | 0 次 17 張 |
    | `carinjour/224493344806` | 完成 | 8 | `postfiles.pstatic.net` 8 | 0 次 8 張 |
    | `basketchild/224446782792` | 完成 | 26 | `postfiles.pstatic.net` 25、`www.revu.net` 1 | 0 次 26 張 |
    | `aprilzhosday/224503798005` | 完成 | 30 | `postfiles.pstatic.net` 30 | 0 次 30 張 |
    | `2min_love/224498167361` | 超過 4 分鐘仍在處理 | — | — | — |
    | `cookie360/224504284827` | 超過 4 分鐘仍在處理 | — | — | — |
    | `castle_star/224429036361` | 完成 | 21 | `postfiles.pstatic.net` 21 | 0 次 21 張 |
  - 判定（2026-12-10）：通過。擷取完成 14 篇、來自 14 個部落格；379 個網址都是 HTTPS、都不轉址；Naver 的圖片主機只有 `postfiles.pstatic.net` 與 `blogfiles.pstatic.net`，都在清單內；外部網站圖片只有 `www.revu.net` 1 張，依設計擋下。

## 2. PR 1：模板同時提供 IMAGE_HOSTS，Go 擴充核准清單

- [x] 2.1 [after: 1.1] 依 design 決策「環境變數改名分兩個 PR」的擴充步驟與「核准清單加入 blogfiles.pstatic.net」，讓模板提供三個主機的 `IMAGE_HOSTS`、Go 的核准清單變成三個主機，而 Python 與 Go 實際使用的清單仍是兩個主機。
  - 模板：`infra/photo-resources.yaml` 的 Python 函式與 `infra/ai-parser.yaml` 的 Go 函式都在 `AI_IMAGE_HOSTS` 旁加上 `IMAGE_HOSTS`。
    - `IMAGE_HOSTS` 的字面值是 `postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net`。
    - `AI_IMAGE_HOSTS` 維持 `postfiles.pstatic.net,mblogthumb-phinf.pstatic.net`。
    - 模板註解說明新舊兩個名稱並存到 PR 2，以及新名稱多了 `blogfiles.pstatic.net`。
  - Go：`apps/backend-go/parser.go` 的 `approvedImageHosts` 加入 `blogfiles.pstatic.net`，註解說明環境設定只能從這份清單挑選。
  - 一致性測試的要求：兩個名稱都在、都是字面值；`IMAGE_HOSTS` 等於 Go 的核准清單 `approvedImageHosts`（三個主機），`AI_IMAGE_HOSTS` 等於原本的兩個主機。
    - `infra/contract/shared/photo_resources_test.go`：允許的環境變數名稱、兩個環境的必要名稱與字面值檢查。
    - `infra/contract/aiparser/ai_parser_test.go`：Go 函式的必要名稱、字面值檢查。
    - `apps/backend-go/infra_contract_test.go`：兩份模板的 `IMAGE_HOSTS` 比對 `approvedImageHosts`，`AI_IMAGE_HOSTS` 比對原本的兩個主機。
  - Go 測試：
    - `validatePhotoParserSettings` 接受三個主機的清單。
    - 環境設定只列兩個主機時，`blogfiles.pstatic.net` 的照片不成為候選，證明 PR 1 的 AI 解析行為不變。
  - 驗證：在 devcontainer 對 `infra/contract` 與 `apps/backend-go` 執行 `go test ./...` 通過。
  - 反向檢查：暫時做以下任一修改，對應的測試會失敗；記下後還原。
    - 把任一模板的 `IMAGE_HOSTS` 拿掉 `blogfiles.pstatic.net`，或刪掉 `IMAGE_HOSTS`。
    - 在任一模板的 `AI_IMAGE_HOSTS` 加上 `blogfiles.pstatic.net`。

- [x] 2.2 [after: 2.1] 升版號並開 PR 1。
  - 後端：在 `apps/backend` 以 `uv version --bump patch` 從 2.0.5 升到 2.0.6，同時更新 `uv.lock`。
  - Go：`apps/backend-go/VERSION` 從 1.0.3 改成 1.0.4。
  - PR 說明附上 1.1 的結果表。
  - 驗證：`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 通過（含 `tests/test_build_config_versions.py`）；PR 1 的 Backend CI、Backend Go CI 與 Infra CI 都成功。

- [x] 2.3 [after: 2.2] 擁有者合併 PR 1。
  - 驗證：Backend CD 部署 2.0.6 並建立 `backend-v2.0.6` tag 與 Release，Backend Go CD 部署 1.0.4 並建立 `backend-go-v1.0.4` tag 與 Release。Python 程式沒有變更；Go 只擴充核准清單，程式仍讀兩個主機的 `AI_IMAGE_HOSTS`，行為不變，不需要另外跑正式 API。

## 3. PR 2：統一打包規則（Python）

- [x] 3.1 [after: 2.3] 依 design 決策「打包前要求任務已完成，拒絕訊息依任務種類決定」，讓「Package action accepts job_id and optional indices」與「Package worker reports why a job cannot be packaged」（由原本的「Regular jobs are packaged without a status check」改名）對一般任務也要求已完成。
  - `jobs.service.get_packageable` 對一般任務檢查狀態，不是 `completed` 就拋出 `JobNotReadyError`。
  - `JobNotReadyError` 帶 `is_ai`；`packager.service.rejection_message(status, *, is_ai)` 回傳四種訊息；`routes/photos.py` 與 `packager/worker.py` 傳入 `error.is_ai`。
  - 測試：
    - 情境「Reject packaging for an incomplete job」範例表的 4 列，都斷言 409、訊息、沒有建立打包文件與快取索引、沒有派送 worker。原本 `test_ai_packaging.py` 標註「Reject packaging for an incomplete AI job」的測試改用新名稱。
    - 情境「Report why a job cannot be packaged」範例表的 5 列，斷言打包變成 `failed` 與對應的訊息、沒有 ZIP。
    - `test_packaging_flow.py` 原本標註「Accept packaging of a regular job that is still processing」的測試改成斷言 409。
  - 驗證：在 devcontainer 執行 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 通過。

- [x] 3.2 [after: 3.1] 依 design 決策「一般任務改用 AI 任務的檔名規則」，讓所有任務的 ZIP 內檔名都由 `packager.filenames.unique_zip_filenames` 產生，備用名稱用相簿位置。
  - `unique_ai_zip_filenames` 改名為 `unique_zip_filenames`，`AI_MAX_FILENAME_BYTES` 改名為 `MAX_FILENAME_BYTES`，刪除 `regular_zip_filename`；`fetcher.download_images` 不再依任務種類選擇規則。
  - 測試：
    - 情境「Name regular-job photos in the ZIP」範例表的 4 列（含 `IMG_1234__1.jpg`、`IMG_1234__1_2.jpg`、`photo.jpg`、`photo_4.jpg`）。
    - 原本「regular-job ZIP entry names」的舊期望值換掉。
    - 既有 AI 檔名測試改呼叫新名稱。
  - 驗證：unittest 通過；`git grep -n "regular_zip_filename\|unique_ai_zip_filenames\|AI_MAX_FILENAME_BYTES" -- apps/backend` 沒有結果。

- [x] 3.3 [after: 3.2] 依 design 決策「所有任務都檢查圖片主機與逐跳轉址」與「核准清單加入 blogfiles.pstatic.net」，完成「Python validates downloads for every job」（由原本的「Python validates downloads from AI extraction jobs」改名）的主機與轉址部分。
  - Python 改讀 `IMAGE_HOSTS`（`get_image_hosts`）；`_AI_ALLOWED_IMAGE_HOSTS` 改名為 `_ALLOWED_IMAGE_HOSTS`，加入 `blogfiles.pstatic.net`。
  - `download_images` 一律以 `follow_redirects=False` 建立用戶端，每張照片都逐跳檢查，最多 4 次（`IMAGE_MAX_REDIRECTS`）。
  - 打包 worker 對所有任務取得主機清單；錯誤訊息拿掉「AI」字樣。
  - `tests/flow_wiring.py` 在匯入時把 `IMAGE_HOSTS` 設為正式模板的三個主機，流程測試與正式環境用同一份清單。
  - 測試：
    - 情境「Reject an image URL or redirect outside the approved hosts」範例表 3 列：沒有對被擋目的地發出請求，照片算下載失敗。
    - 情境「Download photos from every approved host」範例表 3 列：三個網址都有發出請求，打包 `completed`、`file_count` 為 3，沒有 `image_host_blocked` 紀錄。
    - 情境「Limit the number of redirects」範例表 2 列。
    - 情境「Fail the package when the approved hosts are not configured」：缺少，以及列出三個主機以外的主機兩種，打包 `failed` 且沒有任何請求。
    - 一般任務建立用戶端時 `follow_redirects` 為 False。
    - 既有 AI 下載測試改用 `IMAGE_HOSTS` 與新函式名稱。
  - 驗證：unittest 通過；`git grep -n "AI_IMAGE_HOSTS\|get_ai_image_hosts\|_AI_ALLOWED_IMAGE_HOSTS\|AI_IMAGE_MAX_REDIRECTS" -- apps/backend` 沒有結果。

- [x] 3.4 [after: 3.3] 依 design 決策「被擋的主機以 JSON 紀錄」，完成「Python validates downloads for every job」的紀錄部分。
  - `helper.log_event` 一律印出一行 JSON，並收進打包 log。
  - `fetcher` 在網址解析得出、但檢查不通過時拋出 `BlockedImageHostError`（帶 `stage`、`scheme`、`host`）。
  - `download_images` 依 `log_fields` 寫出 `event: "image_host_blocked"` 的紀錄；打包 worker 傳入 `package_id`、`job_id` 與 `parser`（`ai` 或 `regular`）。
  - 測試（擷取標準輸出）：
    - 範例表「Blocked destinations」的 3 列各產生一行可被 `json.loads` 解析的紀錄，欄位與值相符，不含路徑、查詢字串與帳密；打包 log 有相同的項目。
    - 未設定 `DEBUG_MODE` 時照樣印出。
    - 無法解析的網址（例如含控制字元）只算下載失敗、不產生這筆紀錄。
  - 驗證：unittest 通過。

## 4. PR 2：Go、模板與一致性測試改用新名稱

- [x] 4.1 [after: 2.3] 依 design 決策「環境變數改名分兩個 PR」的切換步驟，讓 Go 讀 `IMAGE_HOSTS`（三個主機），兩份模板只剩 `IMAGE_HOSTS`。
  - Go：
    - `apps/backend-go/parser.go` 改讀 `IMAGE_HOSTS`。設定錯誤的訊息與註解改用新名稱，錯誤分類 `setupCategoryInvalidImageHosts` 不變。
    - `apps/backend-go/worker.go` 的註解跟著改。
    - `apps/backend-go/secret_test.go` 的環境變數替身改用新名稱。
  - 模板：`infra/photo-resources.yaml` 與 `infra/ai-parser.yaml` 移除 `AI_IMAGE_HOSTS`。
  - 一致性測試：`infra/contract/shared`、`infra/contract/aiparser` 與 `apps/backend-go/infra_contract_test.go` 只接受 `IMAGE_HOSTS`，值等於 Go 的核准清單（三個主機）；出現 `AI_IMAGE_HOSTS` 時失敗。2.1 為 `AI_IMAGE_HOSTS` 加上的兩個主機比對一併移除。
  - 驗證：在 devcontainer 對 `apps/backend-go` 與 `infra/contract` 執行 `go test ./...` 通過。
  - 反向檢查：暫時在任一模板加回 `AI_IMAGE_HOSTS`，一致性測試會失敗；記下後還原。

## 5. PR 2：文件、版號與整體驗證

- [x] 5.1 [after: 3.4, 4.1] 文件改成部署 PR 2 之後的實際行為，內容逐處審閱。
  - `apps/backend/CLAUDE.md`：`filenames`、`fetcher` 的說明（核准主機為三個），以及打包流程中「所有任務需已完成」。
  - `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`：環境變數名稱與核准主機。
  - `apps/backend-go/README.md`：`IMAGE_HOSTS` 與核准主機。
  - `infra/README.md`：所有提到 `AI_IMAGE_HOSTS` 的段落與「AI 費用的緊急關閉」的步驟。
  - 驗證：`git grep -n "AI_IMAGE_HOSTS" -- . ':!openspec'` 沒有結果；文件裡列出核准主機的地方都是三個主機。

- [x] 5.2 [after: 5.1] 升版號並完成整體驗證。
  - 版號：後端在 `apps/backend` 以 `uv version --bump minor` 從 2.0.6 升到 2.1.0（同時更新 `uv.lock`）；`apps/backend-go/VERSION` 從 1.0.4 改成 1.0.5。
  - 驗證（都在 devcontainer 執行）：
    - unittest 全部通過，含 `tests/test_architecture_boundaries.py` 與 `tests/test_build_config_versions.py`。
    - `uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 通過。
    - `apps/backend-go` 與 `infra/contract` 的 `go test ./...` 通過。
    - design「Implementation Contract」的 `git grep` 驗收沒有結果。
    - 依 design 決策「舊快取的 ZIP 不重建」，`packager/selection.py` 的 `cache_key` 與快取相關測試沒有修改，照常通過。

- [x] 5.3 [after: 5.2] 開 PR 2。
  - 說明列出使用者會看到的變化，與 PR 1 的關係。
  - 驗證：Backend CI、Backend Go CI 與 Infra CI 都成功。

## 6. 測試環境演練與正式環境確認

- [x] 6.1 [after: 5.3] 測試環境演練（需擁有者授權執行 Deploy Test、讀寫測試 bucket 與查詢測試環境的 CloudWatch Logs）：以 Deploy Test 部署 PR 2 的分支，模板取自已含 PR 1 的 `main`。
  - 一般任務：以真實文章跑一次擷取並打包全部，ZIP 內檔名符合 spec 的規則、`file_count` 等於照片數。
  - `blogfiles.pstatic.net` 的照片：以 `https://blog.naver.com/danharutravel/224192039897`（或 1.1 中其他含這個主機的文章）擷取並打包全部，`file_count` 等於照片數，Logs Insights 查不到這次打包的 `image_host_blocked` 紀錄。
  - 一般任務還在處理中：送出擷取後立刻要求打包，回 409「照片擷取尚未完成，請稍後再試。」。
  - AI 任務：跑一次 AI 解析並打包，兩者都 `completed`，證明 Go 讀得到 `IMAGE_HOSTS`。
  - 被擋主機：在測試 bucket 寫入一份已完成的一般任務，`image_urls` 含一個核准主機的網址與 `https://images.example/a.jpg`。打包後 `completed`、`file_count` 為 1，以 Logs Insights 篩選 `event = "image_host_blocked"` 查到一筆，`host` 為 `images.example`、`stage` 為 `url`。
  - 驗證：以上結果記在 PR 2 說明。
  - 演練紀錄（2026-12-11，Deploy Test run 48600361129 部署 commit `b2aad3f`，模板取自 `main`）：
    - 一般任務 `agrippa0603/224502345639`：4 張，打包 `completed`、`file_count` 4，ZIP 檔名與 `unique_zip_filenames` 算出的相同。
    - `blogfiles.pstatic.net`：`danharutravel/224192039897` 共 14 張（`postfiles` 11、`blogfiles` 3），打包 `completed`、`file_count` 14，檔名相符；這次打包沒有 `image_host_blocked` 紀錄。
    - 處理中要求打包：同一篇文章送出擷取後立刻要求打包，回 409「照片擷取尚未完成，請稍後再試。」。
    - AI 任務：解析同一篇文章 `completed`，選出 14 張（含 `blogfiles` 3 張），打包 `completed`、`file_count` 14。
    - 被擋主機（做法改變）：兩個身分都沒有測試 bucket 的寫入權限（`naver-test-deployer` 只有 `head-bucket`，`naver-prod-deployer` 的 `s3:PutObject` 被拒），無法寫入假任務。改用 1.1 中含外部網站圖片的真實文章 `basketchild/224446782792`（26 張，其中 1 張是 `www.revu.net`）：打包 `completed`、`file_count` 25，檔名相符；函式日誌有一行 `{"event": "image_host_blocked", "package_id": …, "job_id": …, "parser": "regular", "stage": "url", "scheme": "https", "host": "www.revu.net"}`，不含網址路徑與查詢字串。
    - 日誌查詢方式：`naver-prod-deployer` 沒有測試日誌群組的 `logs:StartQuery`（Logs Insights），改用 `aws logs filter-log-events --filter-pattern '"image_host_blocked"'` 查詢。過去 90 分鐘只有外部圖片文章的打包留下這筆紀錄。
    - `naver-prod-deployer` 經擁有者授權，由 `naver-root` 暫時啟用：2026-12-11 01:21:35 啟用，01:22:44 停用（台北時間）。
    - 演練中發現的既有問題（不在這個 change 的範圍）：同一個執行環境跑過 3 次擷取後，打包開始失敗，錯誤為 `[Errno 28] No space left on device`。擷取時 Chromium 以 `--disable-dev-shm-usage` 等設定把檔案寫在 `/tmp`，記憶體用量隨每次擷取遞增（1137 → 1192 → 1436 MB），推測殘留檔案佔滿 512 MB 的暫存空間。這個環境之後的打包都失敗，約 13 分鐘後換到新的執行環境才恢復。正式環境的設定相同，建議另開 issue 追蹤。

- [x] 6.2 [after: 6.1] 擁有者合併 PR 2 後，完成正式環境確認。
  - CD：Backend CD 部署 2.1.0 並建立 `backend-v2.1.0` tag 與 Release；Backend Go CD 部署 1.0.5 並建立 `backend-go-v1.0.5` tag 與 Release。
  - 正式 API：一般任務擷取一篇文章並打包全部，`completed` 且 ZIP 內檔名符合 spec；AI 解析一篇文章成功 `completed`。
  - 驗證：結果記在 PR 2 的留言。
  - 確認紀錄（2026-12-11，PR 2 #96 以 squash 合併為 `1d14514`，結果留言在 #96）：
    - Backend CD（run 48685618508）部署 2.1.0，建立 `backend-v2.1.0` tag 與 Release；Backend Go CD（run 48685684353）部署 1.0.5，建立 `backend-go-v1.0.5` tag 與 Release。兩個 tag 都指向 `1d14514`。
    - 正式 API，文章 `danharutravel/224192039897`（14 張，`postfiles` 11、`blogfiles` 3）：處理中要求打包回 409「照片擷取尚未完成，請稍後再試。」；一般任務擷取 `completed`，打包全部 `completed`、`file_count` 14，ZIP 檔名與 `unique_zip_filenames` 算出的相同。
    - AI 解析同一篇文章 `completed`，選出 14 張（含 `blogfiles` 3 張），打包全部 `completed`、`file_count` 14。
    - 演練中發現的既有問題另開 issue：#97（`/tmp` 用完導致打包失敗）、#98（一般任務停在 `processing`）。
