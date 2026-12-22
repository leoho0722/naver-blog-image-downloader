## 1. 限制瀏覽器連得到的主機

- [x] 1.1 擴充擷取測試共用的假 Playwright（`apps/backend/tests/browser_fakes.py`），讓測試看得到啟動參數，也能模擬請求被擋下、頁面回應、提示視窗與框架換頁，既有測試的行為不變：
  - 假的 chromium 記下每次 `launch` 收到的參數。
  - 假的瀏覽器環境與頁面接受 `on(<事件>, 處理函式)`；`PageBehavior` 能設定「開啟頁面時」與「等待圖片時」各要送出哪些 `requestfailed`、`response` 與 `dialog` 事件。
  - 假的請求帶網址、是不是導覽、所屬的框架，能模擬「讀取所屬框架時拋出例外」；假的回應帶網址與狀態碼；假的提示視窗帶文字並記下有沒有被關閉。
  - 假的框架有 `url`，預設是 `goto` 收到的網址，`PageBehavior` 能改成別的網址。
  - 驗證：在 devcontainer 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_browser_cleanup test_extraction_result test_identifier_comments`，全部通過，前兩支測試的測試數和修改前相同（兩次的數字記在這個任務下方）。
  - 結果（2026-12-21）：修改前後都是 `test_browser_cleanup` 7 個測試、`test_extraction_result` 6 個測試，全部通過；`test_identifier_comments` 通過。

- [x] 1.2 依設計「核准整個 naver.com 與 pstatic.net 網域」與「網域清單只寫一份，放在新模組 extraction/browser_hosts.py」，建立 `extraction.browser_hosts`：
  - 啟動參數由核准網域的常數組出，內容和設計「以 host-resolver-rules 在瀏覽器的網路層限制主機」寫的那一行逐字相同；判斷主機是否核准的函式用同一份常數。
  - 模組只匯入標準函式庫與 `helper`。
  - 先寫 `apps/backend/tests/test_browser_hosts.py`：情境「判斷主機是否核准」的範例表逐列寫死成測試資料，另有一個測試比對完整的啟動參數字串。
  - 驗證：`PYTHONPATH=src:tests uv run --no-sync python -m unittest test_browser_hosts test_architecture_boundaries test_identifier_comments` 全部通過。

- [x] 1.3 [after: 1.1, 1.2] 實作 spec 需求「擷取用的瀏覽器只連得到 Naver 的主機」的瀏覽器端，以及修改後的既有需求「Python opens only Naver blog URLs」：`download_images_from_naver_blog` 啟動的 Chromium 帶有 1.2 的啟動參數，其他啟動參數不變。
  - 既有需求的部分只改了範圍說明：第一個開啟的網址仍是認領回來的任務的正規網址，這部分的程式不改，由 `test_extraction_flow` 既有的情境測試確認。
  - 先在 `test_browser_cleanup.py` 或 `test_extraction_result.py` 加測試：以假的 Playwright 執行一次擷取，啟動參數裡剛好有一個 `--host-resolver-rules`，內容等於 1.2 的參數。
  - 驗證：這個測試在修改 `apps/backend/src/extraction/naver.py` 之前失敗、之後通過；`test_browser_cleanup`、`test_extraction_result` 與 `test_extraction_flow` 全部通過。

## 2. 被擋下的導覽

- [x] 2.1 [after: 1.3] 實作 spec 需求「被擋下的導覽留下紀錄，文章頁面離開 Naver 時以固定說明失敗」，依設計「文章頁面離開 Naver 時回固定說明」與「被擋的導覽每次擷取最多印一行」：
  - `extraction.browser_hosts` 的記錄物件接收 `requestfailed` 事件，只收「是導覽、而且主機未核准」的請求；記下最上層框架是否曾被擋，以及去重後最多 5 個主機。處理函式不拋出例外，讀不到所屬框架時當成不是最上層框架。
  - `download_images_from_naver_blog` 多一個必填參數 `job_id`，瀏覽器關閉之後有導覽被擋才印一行 `extraction_navigation_blocked`；最上層框架曾被擋而且沒有照片時，結果改成固定說明。
  - 取代這個函式的替身一起接受 `job_id`：`flow_fakes.py` 的擷取替身，以及 `test_extraction_deadline.py` 兩個卡住擷取的替身；直接呼叫它的 `test_browser_cleanup.py` 與 `test_extraction_result.py` 也補上。
  - 先寫測試，涵蓋這個需求的三個情境與範例表每一列，另外確認紀錄不含網址的路徑與查詢字串；測試上方標 `# spectra-scenario: backend-photo-extraction / <情境名稱>`。
  - 驗證：新測試在實作之前失敗、之後通過；後端全部單元測試通過。

## 3. 文章不存在與別篇文章的照片

- [x] 3.1 依設計「失敗種類寫在任務結果的 failure_category」，兩個後端都能表達「文章不存在」這種失敗，任務服務原樣保存：
  - Python 在 `data_models.py` 加上失敗種類的常數（值是 `article_not_found`）；`DownloadResult` 多一個選填的 `failure_category`，沒有值時 `to_dict()` 不輸出這個欄位。
  - Go 的 `JobResult` 多一個 `failure_category`，空值時不輸出；`worker.go` 的失敗分類加上同一個值。
  - `contracts/job/operations.json` 新增範例 `fail_stores_article_not_found`：`fail` 的 `result` 帶 `failure_category`，`stored_after` 原樣保存；Go 的 `job_service_client_test.go` 替它加上預期。
  - 驗證：`test_job_operation_contracts`、`test_extraction_result`、`test_identifier_comments` 通過；`apps/backend-go` 的 `go test -race -count=1 ./...` 通過。範例加進契約檔而 Go 還沒加上預期時，Go 的測試會失敗並指出這個範例。

- [x] 3.2 [after: 3.1] 依設計「文章不存在的任務回 404，其他失敗維持 500」，修改既有需求「The job service answers the job status route」與「The job status route reports the stored regular job」對應的查詢路由（`routes/jobs.py`）：
  - 失敗的任務帶 `failure_category: "article_not_found"` 時回 404，內容帶 `job_id`、`status`、`result` 與最上層的 `error`；其他失敗維持 500，任務不存在的 404 不變。
  - `result` 不是物件或 `failure_category` 不是字串時照舊回 500，不拋出例外。
  - 先寫測試，涵蓋情境「文章不存在的任務回 404」的每一列與「Query a stored regular job」新增的一列。
  - 驗證：新測試在實作之前失敗、之後通過；`test_resource_routes`、`test_ai_job_state` 與 `test_regular_job_submission` 通過，其中包含情境「重送不存在的文章的任務」的一般任務那一列（回 500）。

- [x] 3.3 [after: 2.1, 3.1] 實作 spec 需求「一般任務只從這篇文章的頁面讀取照片」與 `photo-jobs` 需求「不存在的文章以文章不存在的失敗結束」的一般任務部分，依設計「照片只從這篇文章的框架讀取」與「文章不存在的依據是 404 或 Naver 的刪除說明」：
  - 新模組 `extraction.article_page` 接收 `response` 與 `dialog` 事件，回報文章是否不存在；每個提示視窗都關閉，處理函式不拋出例外。另提供「框架是否仍是這篇文章」的判斷，用 `normalize_blog_url` 比對。只匯入標準函式庫與 `blog_url`。
  - 擷取函式在頁面載入之後、等到 `mainFrame` 之後各檢查一次，已經確定不存在就不再等待；讀取圖片元素之前確認框架仍是這篇文章；沒有照片時依需求寫的順序決定結果。
  - 先寫 `test_article_page.py` 與 `test_extraction_result.py` 的測試：需求的三個情境、四種結果的先後順序、其他部落格或其他編號的 404 不算證據、提示視窗文字不是刪除說明時也會被關閉。
  - 驗證：新測試在實作之前失敗、之後通過；後端全部單元測試通過。

- [x] 3.4 [after: 3.1] 實作 spec 需求「AI 任務讀不到不存在的文章時以文章不存在結束」，依設計「Go 在讀不到正文之後才看不存在的證據」：
  - `readArticleCandidates` 的讀取順序與次數不變；原本要回 `errArticleRead` 而且有證據時改回 `errArticleNotFound`，`classifyParseFailure` 對應到 `article_not_found` 與固定說明，送出的 `result` 帶 `failure_category`。桌面版轉到另一篇文章時照舊回 `errArticleRead`。
  - 先寫測試，涵蓋這個需求的兩個情境與範例表每一列，以及情境「重送不存在的文章的任務」的 AI 任務那一列。
  - 既有測試裡以 404 模擬「讀不到」的案例（`article_test.go` 的「頁面讀取失敗」與「page read fails」）改成預期文章不存在；測試共用的假連線對沒準備的網址也回 404，因此受影響的其他案例要逐一確認原意，改用 503 或改預期。
  - `apps/backend-go/README.md` 的失敗分類表與 `parse_failed` 欄位說明補上 `article_not_found`，並寫明它會讓查詢回 404。
  - 驗證：新測試在實作之前失敗、之後通過；`go test -race -count=1 ./...`、`gofmt -l .` 與 `go vet ./...` 通過。
  - 實作前的失敗：新測試 `article_not_found_test.go` 的四個「不存在」案例、`article_test.go` 的「文章不存在」「article does not exist」，以及 `worker_claim_test.go` 失敗分類表的兩列都失敗（得到「讀不到文章」）；三個「讀不到」案例照舊通過。實作後全部通過。
  - 以 404 模擬「讀不到」的既有案例共三處（`article_test.go` 兩處、`observability_test.go` 一處）改用 503，並另外加上 404 的案例；靠「沒準備的網址回 404」的其他案例沒有受影響，全部通過。
  - `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...` 通過。

## 4. 以真實的 Chromium 驗證

- [x] 4.1 [after: 3.3] 依設計「真實 Chromium 的測試手動在映像裡執行，不放進 CI」，新增 `apps/backend/tests/test_extraction_in_chromium.py`：
  - 測試自己在本機 443 埠起 HTTPS 伺服器（自簽憑證當場產生），依 `Host` 標頭分辨 `blog.naver.com`、`section.blog.naver.com` 與 `external.test` 並計算各自收到的請求數，直接呼叫 `download_images_from_naver_blog`。
  - 涵蓋情境「外部主機收不到瀏覽器的請求」的八種方式、「外部小工具被擋時照常取得照片」、「文章頁面離開 Naver 而沒有照片」的兩種時機、「不採用文章列表的照片」與「文章頁面本身就是不存在的證據」的每一列。
  - 開始前先確認 `external.test` 連得到（直接以 Python 送一個請求），避免因為主機本來就連不到而空轉通過。
  - `REAL_BROWSER_TESTS` 不是 `1` 時整支略過；擷取模組在確定要執行之後才匯入，不影響 `flow_wiring.py` 對匯入順序的檢查。
  - 驗證：
    - 以 `apps/backend/Dockerfile` 建本機映像，用 `docker run --rm --network none`、三個 `--add-host` 與 `REAL_BROWSER_TESTS=1` 執行，全部通過、沒有略過。
    - 暫時拿掉啟動參數再跑一次，「外部主機收不到瀏覽器的請求」會失敗；暫時拿掉框架檢查再跑一次，「不採用文章列表的照片」會失敗。三次的結果與耗時記在這個任務下方。
    - 在 devcontainer 執行全部單元測試時，這支測試顯示為略過，其他測試照常通過。
  - 以 `apps/backend/Dockerfile` 建的映像（`linux/arm64`）斷網執行：5 個測試全部通過、沒有略過，60 秒。外部主機的檢查除了請求數，也看 TLS 交握時指定的主機名稱，連線在送出請求之前就中斷也抓得到。
  - 拿掉啟動參數：107 秒，11 處失敗，包含「外部主機收不到瀏覽器的請求」的全部八種方式（外部主機各收到 1 個請求）。
  - 拿掉框架檢查：60 秒，「不採用文章列表的照片」失敗，得到文章列表的 3 張照片。兩次都以另一份改過的原始碼掛進容器，沒有動到 repo 的檔案。
  - devcontainer 的全部單元測試：這支顯示為略過，其他照常通過。
  - 另外用同一個映像連真實的 Naver（2026-12-21）：5 篇正常文章的張數和先前量測相同（12、23、14、111、4），4 篇不存在的文章都是 `article_not_found`，耗時 0.9 到 1.6 秒，2 篇不公開的文章都是「無法讀取這篇文章」。11 篇裡有 3 篇印出 `extraction_navigation_blocked`，都是 `main_frame: false`、`hosts: ["blog.naverblogwidget.com"]`（側欄小工具）。
  - 上面的 `--network none` 已被取代：後來加上 WebRTC 的測試，要改用 Docker 的內部網路，現行指令以 `apps/backend/CLAUDE.md` 為準（理由見「變更紀錄」）。

## 5. 文件與版號

- [x] 5.1 [after: 3.2, 3.4, 4.1] 文件寫明新的行為，讀者不看程式也查得到限制、回應碼、紀錄與處理方式：
  - `apps/backend/README.md`、`docs/README_zh-TW.md`、`docs/README_en-US.md`：`GET /api/jobs/{job_id}` 的狀態碼補上文章不存在的 404 與回應範例，並說明怎麼和「任務不存在」分辨；背景擷取的「擷取」步驟補上瀏覽器只連得到核准網域、只從這篇文章讀照片，以及三句固定說明；「擷取 worker 的紀錄」補上 `extraction_navigation_blocked` 與欄位；目錄樹加上新的模組與測試。三份內容一致。
  - `infra/README.md` 的「日常觀察」：加上查詢 `main_frame` 是 `true` 的紀錄，並說明側欄小工具造成的 `main_frame: false` 是正常的；寫明 Naver 換網域或換文章網址形式時的徵兆（多篇文章同時「等待圖片元素超時」或「無法讀取這篇文章」）與處理方式。
  - `apps/backend/CLAUDE.md`：在「架構上不能改變的事」加上「瀏覽器只連得到核准網域」與「照片只從這篇文章的框架讀取」；在「改動時要一起改的地方」寫明升級 Playwright，或修改瀏覽器設定、導覽與等待步驟時，要在新的映像裡跑 `test_extraction_in_chromium.py`，附完整指令；「Python 與 Go 共用的名稱」補上失敗種類。
  - 驗證：內容審查；以 `grep -rn "extraction_navigation_blocked" apps/backend infra/README.md` 與 `grep -rn "article_not_found" apps/backend apps/backend-go/README.md` 確認三份 README 都改到。
  - `extraction_navigation_blocked` 與 `article_not_found` 在三份後端 README 都有；`README.md` 與 `docs/README_zh-TW.md` 這次新增的內容除了表格對齊以外相同。Go 的 `README.md` 已在 3.4 補上。
  - `apps/backend/CLAUDE.md` 的映像測試指令照抄執行一次：5 個測試通過、沒有略過。

- [x] 5.2 兩個後端的版號：後端 `3.1.4` → `3.2.0`（在 `apps/backend` 執行 `uv version --bump minor`，`pyproject.toml` 與 `uv.lock` 一致），Go 後端 `1.0.13` → `1.1.0`（`apps/backend-go/VERSION`）。動手前先 `git fetch origin` 並確認 `main` 仍是這兩個版號，不是的話從當時的版號往上跳。驗證：在 devcontainer 執行 `uv sync --locked` 與 `test_build_config_versions` 通過；`git diff origin/main` 顯示兩個版號各只跳一次。

## 6. 完整驗證與上線

- [x] 6.1 [after: 5.1, 5.2] 在 devcontainer 跑完整驗證，結果記在這個任務下方：後端 `unittest discover -s tests`、`ruff check .`、`ruff format --check .`，Go 後端 `go test -race -count=1 ./...`、`gofmt -l .` 與 `go vet ./...` 全部通過；repo 根目錄 `spectra validate restrict-extraction-browser-hosts` 通過。
  - 後端：903 個測試通過、1 支略過（`test_extraction_in_chromium.py`，另外在映像裡執行，見 4.1），`ruff check .` 與 `ruff format --check .` 通過。
  - Go 後端：`gofmt -l .` 沒有輸出，`go vet ./...` 與 `go test -race -count=1 ./...` 通過。
  - 另外跑了 `infra/contract` 的 `gofmt`、`go vet` 與 `go test -race -count=1 ./...`，全部通過（這次沒有改模板）。
  - `spectra validate restrict-extraction-browser-hosts` 通過，`spectra analyze` 沒有發現問題。

- [x] 6.2 [after: 6.1] 測試環境驗收：開 PR、CI 通過後，以 Deploy Test 部署 PR 分支，經測試 API 送出下列文章，每個任務的狀態碼、張數、`elapsed_time` 與日誌查詢結果記在這個任務下方：
  - 正常文章（一般任務）`14bogang/224508317507`、`edament/224238392216`、`danharutravel/224192039897`、`b_melda/224502579003`、`agrippa0603/224502345639`：都是 `completed`，照片數和設計「量測：主機限制（2026-12-21）」相同，依序是 12、23、14、111、4。數字不同時，先在本機映像以修改前的程式重新量測當下的張數，再判斷是文章改過還是這次的改動造成的。
  - 不存在的文章（一般任務與 AI 任務各一次）`ecopiagp/221501832866`、`dangjin_fc/222208540065`、`afreecatvblog/222091129181`，依序是設計「量測：看不到的文章（2026-12-21）」的三種不存在：查詢都回 404 與「找不到這篇文章，可能已被刪除，或網址有誤。」；一般任務的 `elapsed_time` 不超過 5 秒；AI 任務沒有 `model_call` 紀錄。
  - 不公開的文章（一般任務）`korailblog/10147348429`、`savethechildrenkr/222008694535`：查詢都回 500 與「無法讀取這篇文章，請確認網址是否正確，或稍後再試。」，沒有照片。
  - 照片函式的日誌沒有 `main_frame` 是 `true` 的 `extraction_navigation_blocked`。
    - 2026-12-21 以 Deploy Test（run 50831009806，commit `2be9a9a`）部署，經測試 API 送出 14 個任務：

      | 任務種類 | 文章 | 查詢 | 張數 | `elapsed_time` |
      | --- | --- | --- | --- | --- |
      | 一般 | `14bogang/224508317507` | 200 `completed` | 12 | 11.34 |
      | 一般 | `edament/224238392216` | 200 `completed` | 23 | 4.56 |
      | 一般 | `danharutravel/224192039897` | 200 `completed` | 14 | 7.31 |
      | 一般 | `b_melda/224502579003` | 200 `completed` | 111 | 8.08 |
      | 一般 | `agrippa0603/224502345639` | 200 `completed` | 4 | 4.25 |
      | 一般 | `ecopiagp/221501832866` | 404，文章不存在的說明 | 0 | 1.51 |
      | 一般 | `dangjin_fc/222208540065` | 404，文章不存在的說明 | 0 | 1.41 |
      | 一般 | `afreecatvblog/222091129181` | 404，文章不存在的說明 | 0 | 2.07 |
      | 一般 | `korailblog/10147348429` | 500，讀不到文章的說明 | 0 | 3.95 |
      | 一般 | `savethechildrenkr/222008694535` | 500，讀不到文章的說明 | 0 | 3.9 |
      | AI | `ecopiagp/221501832866` | 404，文章不存在的說明 | 0 | 0 |
      | AI | `dangjin_fc/222208540065` | 404，文章不存在的說明 | 0 | 0 |
      | AI | `afreecatvblog/222091129181` | 404，文章不存在的說明 | 0 | 0 |
      | AI（額外確認正常文章） | `edament/224238392216` | 200 `completed` | 23 | 2.53 |

    - 照片函式的日誌：`main_frame` 是 `true` 的 `extraction_navigation_blocked` 是 0 筆，`false` 的有 3 筆，主機都是側欄小工具的 `blog.naverblogwidget.com`；沒有錯誤紀錄。
    - 以同一把 `Idempotency-Key` 重送 6 個文章不存在的任務，都回 202、接著查詢仍是 404。和 spec 原本寫的「回 500」不同，原因與更正見「變更紀錄」。
    - AI 函式的日誌（唯讀身分查詢）：三個不存在的文章都有 `parse_failed`，沒有 `model_call`；只有正常文章那個任務有 1 筆 `model_call`。
  - `infra/README.md` 的查詢改用 `main_frame = 1`，不依賴 JSON 的空白格式。以測試環境的 3 筆紀錄確認：`main_frame = 0` 和原本比對文字的寫法查到相同的 3 筆；把同一批紀錄的 `false` 換成 `true` 再解析，值是 `1`，`= 1` 查到 3 筆。
    - 最後一版（commit `905671d`，搬動 `first_error_message`）以 Deploy Test（run 50836295876）重新部署後複驗 4 個任務：`edament/224238392216` 23 張、`ecopiagp/221501832866` 404（4.27 秒）、`korailblog/10147348429` 500、AI 任務 `afreecatvblog/222091129181` 404，說明都和上表相同。

- [x] 6.3 [after: 6.2] 正式環境確認：PR 合併後，Backend CD 與 Backend Go CD 都成功並建立 `backend-v3.2.0` 與 `backend-go-v1.1.0` tag；以一般任務送出 6.2 的兩篇正常文章與一篇不存在的文章，結果和測試環境相同；再以 Claude in Chrome 在正式網站送出那篇不存在的文章，確認畫面顯示「找不到這篇文章，可能已被刪除，或網址有誤。」。驗證：兩個 CD 的 run、tag、三個任務的結果與畫面截圖記在這個任務下方。
    - PR #230 於 2026-12-22 合併（`ebaf8f8`）。Backend CD（run 50841175252）與 Backend Go CD（run 50841252626）都成功，`backend-v3.2.0` 與 `backend-go-v1.1.0` tag 已建立。
    - 正式環境的一般任務：`14bogang/224508317507` 200 `completed`、12 張、10.91 秒；`edament/224238392216` 200 `completed`、23 張、7.69 秒；`ecopiagp/221501832866` 404 與文章不存在的說明、4.22 秒。結果和測試環境相同。照片函式的日誌沒有錯誤，也沒有 `extraction_navigation_blocked`。
    - 以 Claude in Chrome 在正式網站（Web 1.9.3）送出 `ecopiagp/221501832866`：畫面顯示「找不到這篇文章，可能已被刪除，或網址有誤。」，可以直接再送出其他網址。截圖附在對話裡，沒有放進 repo。

## 變更紀錄

- 2026-12-21：取消原本的「Backend CI 的 `image` job 建好映像後，在不連外網的容器裡執行真實瀏覽器的測試」。使用者質疑必要性之後收回，改由設計「真實 Chromium 的測試手動在映像裡執行，不放進 CI」取代；4.1 保留測試檔並在本機映像執行。
- 2026-12-21：使用者要求把「文章不存在時回 404」併進這個 change，新增 3.1 到 3.4。
- 2026-12-21：審查 PR #230（`/code-review`）之後補上三處，程式、測試與 spec 一起改，已完成的任務不重開：
  - WebRTC 能對任何 IP 位址送出 UDP，`--host-resolver-rules` 擋不到。加上第二個啟動參數，並在 `test_extraction_in_chromium.py` 加上測試；測試先拿掉第二個參數確認封包送得到，再確認加上之後是 0。4.1 寫的 `--network none` 改成 Docker 的內部網路：沒有網卡時 WebRTC 本來就不送封包，測不出來。
  - 文章裡嵌入另一篇已刪除的文章時，正常文章會被說成不存在。提示視窗不再單獨當成證據，要同時看讀圖片的框架。
  - Go 原本只看桌面版文章頁的刪除說明，`mainFrame` 與手機版也一起看，和 `photo-jobs` 的定義一致。
  - 重新驗證：後端 906 個測試、Go 後端全部測試、真實 Chromium 的 7 個測試（65 秒）都通過；連真實 Naver 的 11 篇結果和 4.1 相同，不存在的文章耗時 0.9 到 1.5 秒。
- 2026-12-21：測試環境驗收（6.2）發現情境「重送不存在的文章的任務」寫錯，已更正 spec、設計、測試、三份後端 README 與 Go 的 README，程式的行為沒有改：
  - 原本寫「兩條提交路由照舊回 500」，實際一直是 202。文章不存在的任務一定被 worker 認領過，`create` 既有的規則先看受理欄位再看狀態，所以算已受理，用戶端接著查詢才得到 404（`backend-job-service` 需求裡 `create` 的判斷順序）。
  - 原本的測試直接準備一個「失敗但從未被認領」的任務，正式環境不會出現這種狀態，所以沒有抓到。一般任務改成 `test_unavailable_article_flow.py` 從提交走到重送與查詢，AI 任務改成任務服務回報已受理。3.2 與 3.4 的描述維持原樣，其中「回 500」以這裡為準。
- 2026-12-21：使用者同意把審查的兩項可選建議直接在這個 PR 做完：`first_error_message` 從 `jobs/submission.py` 搬到 `data_models.py`，查詢路由不再為它匯入提交流程，行為不變；日常觀察的查詢改用 `main_frame = 1`。
