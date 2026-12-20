## 1. 測試替身搬到共用模組（行為不變）

- [x] 1.1 依設計「擷取結果測試沿用假的 Playwright，替身搬到 tests/browser_fakes.py」，把 `apps/backend/tests/test_browser_cleanup.py` 裡的九個類別（`PageBehavior`、`FakeElement`、`FakeFrame`、`FakePage`、`FakeBrowserContext`、`FakeBrowser`、`FakeChromium`、`FakePlaywright`、`FakeSyncPlaywright`）原樣搬到新的 `apps/backend/tests/browser_fakes.py`：
  - 模組開頭的 docstring 說明它是擷取測試共用的假 Playwright、不匯入後端任何模組；類別內容、欄位與各自的註解不改（`PageBehavior` 的說明在任務 2.1 才改）。
  - `test_browser_cleanup.py` 改從 `browser_fakes` 匯入這九個類別，不再自己定義；它的 docstring 補一句替身的位置。
  - 驗證：在 devcontainer 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_browser_cleanup test_architecture_boundaries`，全部通過，`test_browser_cleanup` 的測試數和搬移前相同（兩次的數字記在這個任務下方）。
  - 紀錄（2026-12-20，devcontainer）：搬移前 `test_browser_cleanup` 7 個測試、與 `test_architecture_boundaries` 合計 60 個，全部通過；搬移後同樣是 7 個與 60 個，全部通過；兩個檔案的 `ruff check` 與 `ruff format --check` 都乾淨。九個類別與原檔逐字相同。
  - 紀錄：`test_browser_cleanup.py` 只匯入它實際用到的 `PageBehavior` 與 `FakeSyncPlaywright`；另外七個類別只在 `browser_fakes.py` 內部互相使用，測試檔匯入它們會被 ruff 的 F401（匯入未使用）擋下。測試檔已不再自己定義任何一個替身，符合這個任務的目的。

## 2. 張數與順序只依圖片元素決定

- [x] 2.1 [after: 1.1] 先寫測試 `apps/backend/tests/test_extraction_result.py`，涵蓋 spec 需求「Extraction counts and orders photos by the article's image elements」的四個情境，每個情境一個測試，測試上方各標一行 `# spectra-scenario: backend-photo-extraction / <情境名稱>`，資料用情境範例裡的網址：
  - 以 `browser_fakes.FakeSyncPlaywright` 取代擷取模組的 `sync_playwright`，直接呼叫 `download_images_from_naver_blog`；比照 `CloseBrowserOnEveryPathTest`，以 `tempfile.tempdir` 與 `TMPDIR` 把專用暫存目錄隔離在測試自己的暫存目錄裡。
  - 四個測試都比對回傳結果：`image_urls`（含順序）、`total_images`、`successful_downloads`、`failure_downloads` 與 `errors`；不以有沒有拋錯或結束碼判斷（舊程式的 `except Exception` 會接住 `MemoryError` 並回傳空結果，見設計「時間戳檔名的測試在測試行程裡暫時調低位址空間上限」）。
  - 「Count photos whose file names hold timestamps」依同一個設計：只在 Linux 執行，呼叫擷取前讀 `/proc/self/status` 的 `VmSize`，把 `RLIMIT_AS` 的 soft limit 設成「`VmSize` 加 256 MiB」與原本 soft limit 兩者中較小的值（hard limit 不變），以 `addCleanup` 還原；不是 Linux、讀不到 `VmSize` 或 `resource.setrlimit` 拋錯時以 `skipTest` 略過，而且不呼叫擷取。測試的 docstring 寫明這三點與「為什麼只比對結果」。
  - 另外三個情境在測試行程裡直接執行，不調整上限。
  - 替身說明配合新用途：`browser_fakes.py` 裡 `PageBehavior` 的說明目前只提 `test_browser_cleanup` 的範例表「extraction paths」，改成說明它是兩支測試共用的假頁面行為；`test_browser_cleanup.py` 裡 `MARKED_IMAGE_URLS` 的註解「依檔名編號由小到大」改成「依假頁面上圖片元素的順序」（兩張圖的順序和現在相同，測試資料不變）。
  - 驗證：程式還沒改時，在 devcontainer 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_extraction_result`，四個測試都因結果不符而失敗（新測試在修正前失敗，符合預期），整支測試在幾秒內結束、沒有吃光 devcontainer 的記憶體；每個測試的失敗摘要（哪個欄位不符）記在這個任務下方。`test_browser_cleanup` 照常全部通過。
  - 紀錄（2026-12-20，devcontainer，修正前的程式）：4 個測試全部失敗（9 個欄位不符），整支 0.1 秒內結束，沒有吃光記憶體：
    - 時間戳檔名：`image_urls` 是空清單、`total_images` 0、`successful_downloads` 0、`errors` 是 `[""]`（舊程式在上限內拋出 `MemoryError`，被 `except Exception` 接住後回傳空結果，和設計描述的機制相同）；`failure_downloads` 0 剛好相符。
    - 文章順序：`image_urls` 被重排成 `1.jpg`、`2.jpg`、`3.jpg`、`photo.jpg`；`failure_downloads` 是 1。
    - 讀不到網址：`failure_downloads` 是 4（期待 2）。
    - 重複網址：`total_images` 是 2（期待 1）、`failure_downloads` 是 1（期待 0）。
  - 紀錄：時間戳檔名的測試跑完後 `RLIMIT_AS` 回到原本的值（devcontainer 原本是 soft、hard 都不設限）；`test_browser_cleanup` 7 個測試通過；`ruff check tests/` 與 `ruff format --check tests/` 乾淨。
  - 紀錄：新測試在取得擷取模組前先 `import flow_wiring`（比照 `test_browser_cleanup.py`），讓測試用的環境變數先設好、擷取模組經由 `app` 載入；否則先執行這支測試時會讓 `flow_wiring` 看守「`app.py` 有匯入擷取模組」的檢查失效。

- [x] 2.2 [after: 2.1] 依設計「張數只依圖片元素計算，不從檔名推算」與「圖片維持文章順序，刪除依檔名數字排序」，修改 `apps/backend/src/extraction/naver.py` 的 `download_images_from_naver_blog`：
  - 依文件順序處理圖片元素；讀不到可用網址的元素計入失敗並留下 `第{位置}張圖片無法取得 URL`；去重後的網址數是 `successful_downloads`，失敗元素數是 `failure_downloads`，`total_images` 是兩者相加。
  - 刪除依檔名數字推算應有張數與缺漏的整段計算，以及 `_sort_urls_by_number`；`_dedup_urls` 保留。
  - 說明文字跟著改：模組 docstring 的「去重、依編號排序」、`download_images_from_naver_blog` docstring 的「去重後按檔名編號排序」、擷取流程裡「去重 + 排序」的註解，都改成依文章順序去重、張數只依圖片元素計算。
  - `apps/backend/src/data_models.py` 的 `DownloadResult` 三個張數欄位的說明改成上面的定義。
  - 註解與 debug 訊息用正體中文；debug 訊息照舊可以記照片網址，不記文章網址。
  - 驗證：`PYTHONPATH=src:tests uv run --no-sync python -m unittest test_extraction_result test_browser_cleanup test_extraction_flow test_extraction_deadline` 全部通過；`grep -n "_sort_urls_by_number\|expected_total\|actual_failures" apps/backend/src` 沒有結果；`grep -n "排序\|編號\|序號" apps/backend/src/extraction/naver.py apps/backend/tests/test_browser_cleanup.py apps/backend/tests/browser_fakes.py apps/backend/tests/test_extraction_result.py` 剩下的結果都和照片依檔名編號排序無關（例如文章編號、行程編號、暫存目錄項目的排序），逐筆確認後記在這個任務下方。
  - 紀錄（2026-12-20，devcontainer）：指定的四支測試共 50 個全部通過，`test_extraction_result` 的 4 個都通過；`ruff check src tests` 與 `ruff format --check src tests` 乾淨；三個識別字在 `apps/backend/src` 沒有殘留。
  - 紀錄：「排序、編號、序號」剩下 8 筆，逐筆確認都不是描述照片依檔名編號排序：
    - `naver.py` 的函式 docstring 與去重處註解各 1 筆，寫的是新規則「不依檔名重新排序」。
    - `naver.py` 2 筆是網址格式裡的「文章編號」。
    - `test_browser_cleanup.py` 2 筆是 core dump 檔名的「行程編號」，以及暫存目錄項目名稱「由小到大排序」。
    - `test_extraction_result.py` 2 筆是模組說明中的需求名稱翻譯，以及說明舊算法把檔名數字「當成序號」。

## 3. 文件與版號

- [x] 3.1 [after: 2.2] 依 spec 需求「Extraction counts and orders photos by the article's image elements」，把說明文件改成修正後的規則：
  - `apps/backend/CLAUDE.md`：
    - `src/extraction/naver.py` 的模組說明拿掉「依編號排序」。
    - 一般擷取流程的「去重 → 按檔名編號遞增排序」改成「依文章順序去重，張數只依圖片元素計算」。
    - 測試清單新增 `tests/browser_fakes.py` 與 `tests/test_extraction_result.py`（說明時間戳檔名的測試在 Linux 暫時調低 `RLIMIT_AS`、非 Linux 略過，四個測試都比對回傳結果）；`tests/test_browser_cleanup.py` 那一條註明替身來自 `browser_fakes.py`。
    - 照片函式記憶體用完那段說明結尾的「根本解法在 #125」改成指出 #125 的原因（依檔名數字推算張數）已在後端 3.0.7 修正；「記憶體用完時任務不會重跑、要等期限才變成 `failed`」的機制說明保留，因為其他原因用完記憶體時仍然如此。
  - `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`：
    - 目錄樹裡 `naver.py` 的註解拿掉「排序」（英文版拿掉 `sort`）。
    - `result` 欄位表描述的是 `GET /api/jobs/{job_id}` 的結果，一般任務與 AI 任務共用；表格只寫兩種任務共同的三條規則：照片依文章順序排列、指向同一個網址的照片只算一張、`total_images` 等於 `successful_downloads` 加 `failure_downloads`。`failure_downloads` 的意思分開說明：一般任務是讀不到可用網址的圖片元素數；AI 任務是選中的照片驗證不過的張數（沒有來源、不是核准圖片主機上的 HTTPS 網址的圖片不成為候選，不計入任何張數）。
  - 驗證：內容審查；`grep -rn "排序\|sort\|序號" apps/backend/CLAUDE.md apps/backend/README.md apps/backend/docs` 沒有描述擷取依檔名排序或序號的文字；`grep -n "#125" apps/backend/CLAUDE.md` 剩下的結果都已說明 #125 已修正或只是歷史紀錄。
  - 紀錄（2026-12-20）：四份文件依上面各點修改，內容逐段審查過。`排序／sort／序號` 只剩兩筆，都和擷取依檔名排序無關：`CLAUDE.md` 的 `worker_event_ignored` 紀錄說明（`accepted_types` 由小到大排序），以及一般擷取流程那一點括號裡的歷史說明（「以前從檔名裡的數字推算張數，並依編號重新排序」）。`#125` 剩四筆：change 03 的第 4 件事（歷史紀錄）、記憶體用完那段（已改成說明 3.0.7 修正的原因）、`test_extraction_result.py` 的測試條目與一般擷取流程（都寫明修 #125）。`browser_fakes` 在 `CLAUDE.md` 出現 3 次、三份 README 各 1 次。英文版 `result.elapsed_time` 的說明在修改時被順手改了寫法，已還原成原本的「Processing time (in seconds)」，不在這次範圍。

- [x] 3.2 後端 patch 版號 `3.0.6 → 3.0.7`：在 `apps/backend` 執行 `uv version --bump patch`，`pyproject.toml` 與 `uv.lock` 都記成 3.0.7。驗證：在 devcontainer 執行 `PYTHONPATH=src:tests uv run --no-sync python -m unittest test_build_config_versions`，通過。

## 4. 完整驗證

- [x] 4.1 [after: 3.1, 3.2] 在 devcontainer 跑完整驗證，結果記在這個任務下方：
  - `apps/backend`：`PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 全部通過（時間戳檔名的測試在 devcontainer 是 Linux，必須真的執行、不是略過）；`uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 乾淨。
  - repo 根目錄：`spectra validate fix-extraction-image-count-and-order` 通過。
  - 紀錄（2026-12-20，devcontainer，四份文件改完之後）：`unittest discover -s tests` 跑 775 個測試，3.0 秒，全部通過；另以 `-v` 單獨跑 `test_extraction_result`，4 個測試都是 ok、沒有略過，時間戳檔名的測試確實在調低的位址空間上限下執行。`ruff check .` 回「All checks passed!」，`ruff format --check .` 回「78 files already formatted」。`spectra validate fix-extraction-image-count-and-order` 回 valid。

- [x] 4.2 [after: 2.2] 本機以 `apps/backend/Dockerfile` 建映像，在記憶體上限 2 GB 的容器裡直接呼叫 `download_images_from_naver_blog('https://blog.naver.com/14bogang/224508317507')`：
  - 正常回傳 12 個網址，容器沒有被記憶體上限中止（修正前 2026-12-20 實測 exit 137）。
  - 回傳的照片順序和文章一致：以瀏覽器開啟文章，對照開頭與結尾各 3 張照片的檔名和回傳網址的順序；或對照同一篇文章的 AI 任務結果（AI 任務依規格也是文章順序）。順序不一致時停下來，在合併前決定怎麼處理。
  - 結果（張數、順序核對的方式與結論、耗時、容器結束碼）記在這個任務下方。
  - 結果（2026-12-20，本機以工作目錄的程式建映像 `naver-fix-verify:local`，`linux/arm64`，和修正前重現 exit 137 用的平台相同）：
    - 容器 `--memory 2g --memory-swap 2g`，結束碼 0，沒有被記憶體上限中止。
    - 回傳 12 個網址；`total_images` 12、`successful_downloads` 12、`failure_downloads` 0、`errors` 空。
    - 擷取耗時 3.74 秒；容器記憶體峰值（cgroup `memory.peak`）725,540,864 位元組，約 692 MiB。
    - 順序核對：Chrome 擴充功能同時連著兩個瀏覽器、無法不經詢問選定，改在同一個映像裡以 Chromium 開啟文章內容頁（`PostView.naver?blogId=14bogang&logNo=224508317507`），捲到底讓圖片排好版面，依每張照片在畫面上的位置（由上到下、由左到右）排序後，和回傳網址的檔名逐張比對：12 張全部一致（不只頭尾各 3 張）；這篇是單欄版面，12 張的左緣都在同一個位置，畫面順序也和 DOM 順序相同。
    - 回傳順序開頭是 `900_1795580883373.jpg`、`SE-e5ed986e-….jpg`、`900_20261120_172811.jpg`，結尾是 `900_20261120_173354.jpg`、`900_20261120_173551.jpg`、`900_1795580881954.jpg`。舊規則會把三張沒有編號的 `SE-…` 檔名移到最後，並依檔名數字重排其他照片，和文章順序不同。
    - 腳本與輸出在本機暫存區（`scratchpad/verify42/` 的 `run_extraction.py`、`visual_order.py`、`14bogang.out`），不進 repo。

## 5. 上線與追蹤

- [x] 5.1 [after: 4.1, 4.2] 開 PR 並審查：commit 用正體中文 Conventional Commits；開好後跑 `/code-review high`；依合併門檻處理 AI 審查意見（只修 🟡 以上與寫錯事實的 🟢，其餘記到後續）。PR 編號與審查結果記在這個任務下方。
  - 紀錄（2026-12-20）：PR #199。`/code-review high` 回報 4 個 🟢：README 三份的 `failure_downloads` 列寫成「沒有取得網址的照片數」，AI 任務不成立（文件寫錯事實，已改成「沒有成功取得的照片數」）；`test_extraction_result.py` 新增的五個識別字用了縮寫（違反 `apps/backend/CLAUDE.md` 的命名規則，已改成完整單字）；漏抓的照片不再被計為失敗、失敗依元素計算不去重（兩個取捨，記進 `design.md` 的 Risks）。
  - 紀錄：LKAIKit 兩輪（`2d6e4ee`、`0adfa5a`）結論都是「🟢 沒有擋合併的問題」，沒有行內討論串。第一輪指出 `CLAUDE.md` 對這支測試比對欄位的描述漏了錯誤清單（文件寫錯事實，已補上）；其餘可選建議（`image_urls` 的說明、位址空間上限的前提、記錄 `img.se-image-resource` 元素數）與上面兩個取捨一起記在 #200。

- [x] 5.2 [after: 5.1] 測試環境確認：以 Deploy Test（`ref` 是 PR 分支）部署後，經測試 API 以一般任務送出 `14bogang/224508317507`、`2min_love/224498167361`、`arium_log/224501487613`、`cookie360/224504284827`：
  - 每個都在 480 秒內變成 `completed`，照片數是 12、20、18、39 張（2026-12-19 量的；作者之後改過文章時，以驗收當下重新量的張數為準，並記下差異）。
  - 每篇回傳的照片順序和文章一致，核對方式同任務 4.2；不一致時在合併前停下來決定。
  - 以 `--profile naver-readonly` 查測試照片函式在這段時間的日誌，沒有 `Runtime.OutOfMemory`。
  - 結果（任務、張數、順序核對的結論、擷取耗時與 Max Memory Used）記在這個任務下方。
  - 結果（2026-12-20，Deploy Test run `50523335724` 部署 `2d6e4ee`；之後的 commit 只改測試與文件，映像裡的程式相同）：四篇都在送出後 17～23 秒 `completed`，三個張數與 2026-12-19 量的相同，`failure_downloads` 都是 0、`errors` 都是空的：
    - `14bogang/224508317507`：12 張，擷取 16.46 秒。
    - `2min_love/224498167361`：20 張，擷取 15.02 秒。
    - `arium_log/224501487613`：18 張，擷取 12.67 秒。
    - `cookie360/224504284827`：39 張，擷取 15.88 秒。
  - 結果：順序核對沿用任務 4.2 的做法，在同一個映像的 Chromium 裡開啟每篇的 `PostView.naver`，捲到底後依畫面位置排序照片。四篇的 `img.se-image-resource` 數量都等於回傳張數（沒有漏抓），DOM 順序等於畫面順序，回傳的順序也和畫面完全一致。舊規則會改變位置的張數：`14bogang` 12 張全部、`arium_log` 18 張全部、`cookie360` 39 張中的 38 張，`2min_love` 0 張。`cookie360` 第一次核對時，等網路閒置逾時 30 秒，改成等頁面 `load` 後成功，和順序無關。
  - 結果：以 `--profile naver-readonly` 查測試照片函式從送出起的日誌，只有四筆 `REPORT`，Duration 14.1～17.8 秒，Max Memory Used 650～773 MiB（上限 2048 MB），沒有 `Runtime.OutOfMemory`、`ERROR` 與 `Traceback`。腳本放在 scratchpad 的 `verify52/`，不在 repo。

- [x] 5.3 [after: 5.2] 擁有者同意後 squash 合併；Backend CD 部署 `backend-v3.0.7` 成功後做正式確認：在正式網站以一般任務送出 `14bogang/224508317507`，變成 `completed`、12 張（或驗收當下重新量的張數），照片順序和文章一致，並能打包下載；以 `--profile naver-readonly` 查部署之後照片函式、任務服務與打包服務的日誌，沒有 `Runtime.OutOfMemory`、`ERROR` 與 `Traceback`。結果記在這個任務下方。
  - 結果（2026-12-20）：擁有者事先授權「CI 沒問題就代為合併」；測試環境確認通過、最新 commit `7df9261` 的 CI 全部通過、LKAIKit 第三輪「🟢 沒有擋合併的問題」、沒有未解決的討論串之後，2026-12-19T18:38:35Z（UTC）squash 合併成 `1453752`。Backend CI 與 Backend CD（run `50524861274`）都成功，建立 `backend-v3.0.7` tag 與 Release；三支函式在 18:42～18:43（UTC）更新完成。
  - 結果：Chrome 擴充功能同時連著兩個瀏覽器、無法指定，所以改用和網站相同的正式 API 步驟確認（提交、輪詢、建立打包、查詢打包）。`14bogang/224508317507` 送出後 18.7 秒 `completed`，12 張全部成功、`failure_downloads` 0、`errors` 空，擷取 10.5 秒；打包 4.7 秒完成，12 個檔案、7,255,233 bytes，以 `Range: bytes=0-3` 讀下載連結得到 `PK\x03\x04`（ZIP 格式，HTTP 206，沒有存檔）。照片順序以任務 4.2 的做法核對，回傳順序和畫面完全一致。
  - 結果：以 `--profile naver-readonly` 統計 18:42（UTC）起三支函式的日誌：照片函式 56 行、1 筆 `REPORT`（Max Memory Used 758 MiB）；任務服務 30 行、9 筆 `REPORT`；打包服務 14 行、3 筆 `REPORT`。三者的 `OutOfMemory`、`ERROR`、`Traceback` 都是 0。

- [x] 5.4 [after: 5.3] 更新 issue 與記憶：
  - 在 #125 留言說明修正範圍、PR、`backend-v3.0.7` 與兩個環境的確認結果，並關閉 #125。
  - 在 #142 留言說明 #125 的根本原因與瀏覽器無關，#142 可以獨立處理。
  - 先讀 #98（proposal 引用了它記下的文章清單），它還開著而且在追蹤這幾篇文章時，留言說明這幾篇已在 `backend-v3.0.7` 修正；已關閉或無關時不留言，並記下理由。
  - 結果（留言連結或不留言的理由）記在這個任務下方。
  - 結果（2026-12-20）：
    - #125：留言說明修正範圍、PR #199、`backend-v3.0.7` 與兩個環境的確認結果（issuecomment-7872768807），並以 completed 關閉。
    - #142：留言說明 #125 的原因是瀏覽器關閉之後的 Python 計算，#142 不必再為了記憶體擋資源類型，可以只處理導覽限制、獨立起草；也指出 design 把拆開 `naver.py` 列為做 #142 時的工作（issuecomment-7872771033）。
    - #98：不留言。它已經關閉（`backend-v2.1.6` 解決了任務停在 `processing`，內文寫明這幾篇仍會擷取失敗、要另外處理記憶體，後續由 #125 承接），#125 的結案留言已經涵蓋這幾篇的結果。
    - 記憶：記憶檔只在 AWS profile 權限的說明裡提到 #125 的量測，內容仍然正確，不需要更新。
  - 封存前補的測試（2026-12-20，PR #201，和封存同一個 PR）：`/spectra-verify` 建議的兩個測試補在 `apps/backend/tests/test_extraction_result.py`，程式不變。
    - `test_read_src_when_data_lazy_src_is_empty`：`data-lazy-src` 是空字串時改讀 `src`，`src` 也沒有可用網址才算失敗。
    - `test_return_zero_counts_when_no_image_element_is_found`：等到圖片但沒有任何圖片元素時，逐欄比對三個張數、網址與錯誤。
    - 兩個都是需求內文的規則、沒有對應的情境範例，所以不加 `spectra-scenario` 標記；`apps/backend/CLAUDE.md` 的測試說明同步改成六個測試。devcontainer 跑 777 個測試全部通過；在暫存的程式複本把讀取規則改壞，第一個測試在四個欄位失敗，確認它不是空轉。
