## Context

- `apps/backend/src/storage/s3.py` 是後端唯一讀取 `S3_BUCKET_NAME` 的地方：載入模組時讀一次，存成常數 `BUCKET_NAME`，同一個模組裡的讀寫、上傳與預先簽名網址都用它。沒有設定時改用正式 bucket 的名稱 `naver-blog-download-jobs`。
- 會載入 `storage` 的只有任務服務（入口 `job_service_app`，經 `jobs.repository`）與打包服務（入口 `packager_app`，經 `packager.repository`）。照片函式的入口 `app` 不能載入 `storage`，由 `apps/backend/tests/test_architecture_boundaries.py` 看守。
- `infra/photo-resources.yaml` 在兩個環境都為這兩支函式設定 `S3_BUCKET_NAME`（匯入 `<環境>-PhotoBucketName`），照片函式沒有這個變數。`infra/contract/shared` 已經檢查這兩點。
- 既有的兩個同類設定 `JOB_SERVICE_FUNCTION_NAME` 與 `EXTRACTION_FUNCTION_NAME`，沒設定或是空字串時拋出 `RuntimeError`，訊息是「<變數名稱> 未設定」。它們每次呼叫才讀，不在載入時讀。
- 相關的既有決定（`spectra decisions` 查詢，沒有任何一條需要推翻）：
  - `02-split-python-backend-by-responsibility` 的 Non-Goals：改成「缺少就失敗」屬於行為變更，留給之後的 change 決定。這個 change 就是處理它。
  - `02-split-python-backend-by-responsibility` /「S3 唯一出口與存放位置唯一定義」：bucket 名稱只在 `storage/s3.py` 讀一次。照舊遵守。
  - `02-split-python-backend-by-responsibility` /「搬移前讓流程測試使用非預設的 bucket 名稱」：流程測試在匯入後端之前，直接把 `S3_BUCKET_NAME` 設成測試名稱。照舊遵守，這也是測試在拿掉預設值之後仍能載入後端的原因。

## Goals / Non-Goals

**Goals:**

- 沒有設定 bucket 名稱時，程式不可能讀寫任何 bucket，尤其是正式 bucket。
- 日誌直接寫出缺少哪個環境變數，不必從 S3 的拒絕訊息反推。
- 有設定時行為完全不變。

**Non-Goals:**

- 不改 `infra/photo-resources.yaml`、參數檔與 `infra/contract`：模板已經有設定，也已經有測試看守。
- 不檢查 bucket 名稱的格式，也不檢查 bucket 是否存在或有沒有權限：那些情況 S3 會直接回錯誤，而且不會連到別的 bucket。
- 不改 `JOB_SERVICE_FUNCTION_NAME`、`EXTRACTION_FUNCTION_NAME` 與 `IMAGE_HOSTS` 讀取的時機。
- 不讓後端自動讀取 `.env`，也不移除 `apps/backend/.env.example` 的 `S3_BUCKET_NAME`。現在沒有程式會讀 `.env` 的這一項，只填檔案的人在本機執行會遇到「未設定」的錯誤，所以兩份後端 README 要說明必須自己匯出。
- 不處理核對「後端與 CI/CD 對齊計畫」時列出的其他項目（圖片主機清單的測試、架構圖、不做的理由），它們另開 PR。

## Decisions

### 缺少 bucket 名稱時在載入模組時就失敗

`storage.s3` 載入時讀取 `S3_BUCKET_NAME`，沒有設定或是空字串就拋出 `RuntimeError("S3_BUCKET_NAME 未設定")`，而且在建立 S3 client 之前拋出。`BUCKET_NAME` 仍是模組常數，其他程式不必改。

- 理由：
  - bucket 名稱是這兩支函式做任何事的前提，缺少時沒有任何請求能正確完成，越早失敗越好。
  - 失敗點只有一個，不會出現做到一半的狀態。例如建立打包時，會先向任務服務取得任務，才寫入打包文件；每次讀寫才檢查的話，會做完前半段才失敗。
  - 打包 worker 有幾處刻意攔下所有例外（例如保存打包 log 失敗時照常結束）。在載入時失敗，這些地方就不可能把設定錯誤吞掉。
  - 改動最小：沿用現在「載入時讀一次」的做法。
- 替代方案「每次讀寫才讀，比照 `JOB_SERVICE_FUNCTION_NAME`」：不採用，原因如上。那兩個變數適合每次呼叫才讀，是因為函式缺少它們時還有別的事能做，例如任務服務沒有 `EXTRACTION_FUNCTION_NAME` 時仍能回應任務查詢。
- 替代方案「保留預設值，但印出警告」：不採用，仍然會讀寫正式 bucket。
- 替代方案「預設值改成測試 bucket 或不存在的名稱」：不採用，錯誤訊息仍然指向錯的地方。

### 空字串視同沒有設定

和 `JOB_SERVICE_FUNCTION_NAME`、`EXTRACTION_FUNCTION_NAME` 的規則相同。空字串送給 S3 只會得到難懂的參數錯誤。只含空白的值不另外處理，也和那兩個變數相同：S3 client 會拒絕這種名稱，不會連到別的 bucket。

### 以新的 Python 行程測試載入失敗

新測試以子行程載入入口模組，檢查結束狀態與錯誤輸出，不在同一個行程裡重新載入 `storage.s3`。

- 理由：重新載入會產生新的 `ConditionalWriteConflict` 類別，已經載入的 `jobs.repository` 與 `packager.repository` 仍拿著舊的類別，之後的測試會因為認不得例外而失敗。子行程也最接近 Lambda 載入函式的情況。
- 子行程的環境變數要明確指定，不能直接沿用父行程的：`flow_wiring` 在父行程設了 `S3_BUCKET_NAME`，沿用的話照片函式的情境會空轉通過。同時移除 `AWS_PROFILE`，避免讀到開發者本機的設定；`PYTHONPATH` 用絕對路徑。
- 失敗的情境在載入入口之前，先把 `boto3.client` 換成一呼叫就拋出另一種錯誤的替身。結果仍是「S3_BUCKET_NAME 未設定」，就證明失敗發生在建立 S3 client 之前，也就不可能讀寫任何 S3 物件。
- 代價：每個子行程都要重新載入 boto3，照片函式的子行程還要載入 Playwright，估計整個測試檔多花數秒（估計值，實作時以單元測試的執行時間確認）。沒有任何決定依賴這個數字。

### 版號用 patch

後端從 3.2.2 升為 3.2.3。這是錯誤修正，兩個環境都有設定這個變數，使用者看得到的行為沒有改變。

## Implementation Contract

**行為**

| `S3_BUCKET_NAME` | 任務服務與打包服務 | 照片函式 |
| --- | --- | --- |
| 有值 | 和現在相同，讀寫那個 bucket | 和現在相同 |
| 沒有設定 | 載入失敗，處理函式不會執行，不讀寫任何 bucket | 照常載入與執行 |
| 空字串 | 同上 | 照常載入與執行 |

**失敗的樣子**

- 載入時拋出 `RuntimeError`，訊息是「S3_BUCKET_NAME 未設定」，不含任何 bucket 名稱。
- 處理函式沒有執行，所以不會印出任何事件紀錄，包括 `complete`、`fail` 以函式錯誤結束時平常會印的 `job_result_failed`。要從日誌裡的「S3_BUCKET_NAME 未設定」與 Lambda 的 `Errors` 指標發現。
- 呼叫端看到的結果依呼叫方式而不同（推論，未實測）：

| 呼叫方式 | 操作 | 呼叫端看到的結果 |
| --- | --- | --- |
| API Gateway | 兩支服務的四條路由 | 500 |
| 同步呼叫任務服務 | `create`、`confirm_dispatch`、`reject_dispatch`、`claim`、`get_packageable`、`save_extraction_log` | 函式錯誤，走各呼叫端既有的處理 |
| 非同步呼叫任務服務 | `complete`、`fail` | 只得到「已排進佇列」，看不到失敗。Lambda 最多重試 2 次，或在佇列待滿 480 秒後丟棄，任務等到期限才收斂成逾時失敗 |

**驗收**

- 新測試檔 `apps/backend/tests/test_s3_bucket_name.py` 涵蓋第一張表中兩支服務的每一格，以及照片函式沒有設定與空字串的兩格，並以 `spectra-scenario` 標記對應 spec 的情境；照片函式有設定變數的那一格由流程測試涵蓋（`flow_wiring.py` 設好變數之後才載入 `app`）。
- 後端完整的單元測試、`ruff check` 與 `ruff format --check` 在 Dev Container 通過。
- `git grep -n "naver-blog-download-jobs" -- apps/backend` 沒有結果。
- 每個後端測試模組在沒有 `S3_BUCKET_NAME` 的環境單獨執行都能載入。
- 合併之前，正式環境兩支函式的 `S3_BUCKET_NAME` 已確認存在而且不是空字串。
- 以這個分支建出的映像，在沒有變數時載入兩個服務的入口會失敗，有變數時成功，照片函式的入口在沒有變數時成功。

**範圍**

- 做：`storage/s3.py` 的讀取規則、沒有先設定變數就載入 `storage` 的測試模組、測試替身與註解裡關於預設名稱的說法、三份 README 的說明、`storage/keys.py` 過時的模組說明、後端版號。
- 不做：見 Non-Goals。

## Risks / Trade-offs

- [模板漏設變數時，兩支服務會完全停擺，不像以前還能勉強運作] → 正式環境以前「勉強運作」是因為預設值剛好正確，測試環境則會被拒絕。`infra/contract/shared` 檢查兩個環境的兩支函式都有這個變數，漏設的模板不會通過 CI。模板以外的修改 CI 看不到，所以合併之前另外確認正式函式的實際設定。
- [任務服務無法啟動時，已經認領的任務送回的結果會遺失，包括已付費的 AI 結果，而且呼叫端的日誌看起來正常] → 只影響故障發生前已認領的任務：認領是同步呼叫，任務服務無法啟動時新的任務不會開始擷取或付費解析。以任務服務的 `Errors` 與 `AsyncEventsDropped` 指標觀察，並寫進 `infra/README.md`。
- [有人在 AWS 主控台手動刪掉變數] → 新的執行環境載入時就失敗，日誌寫明原因，比悄悄改用寫死的名稱容易發現。重新部署不會恢復：模板沒有變更時變更集是空的，版號已有 tag 時 Backend CD 也會略過。要把變數設回部署中模板的值，再以漂移偵測確認；以 `update-function-configuration` 設定環境變數會整組取代，要帶齊這支函式的全部變數。
- [測試在設定變數之前就載入 `storage`，改完後會載入失敗] → 以語法樹展開每個測試檔的匯入檢查過（2027-01-02）：只有 `test_packaging_error_codes.py` 會載入 `storage`（經 `packager.error_codes` 與 `packager.repository`），卻沒有先匯入 `flow_wiring`。這個檔案要一起改。完整測試抓不到這種問題，因為較早執行的測試模組已經設好變數，所以另外逐一單獨執行每個測試模組。

## Migration Plan

1. 合併之前，以唯讀身分 `naver-readonly` 確認正式環境兩支函式的 `S3_BUCKET_NAME` 存在而且不是空字串。缺少時先恢復設定，不合併。
2. 合併後由 Backend CD 部署 3.2.3。模板沒有變更，函式的環境變數不變，只換映像。
3. CD 成功後，在正式網站完成一次照片擷取與打包下載，確認兩支服務都能啟動。CD 本身不會呼叫函式，所以 CD 成功不能代替這一步。
4. 回復：還原這個 commit 並再升一個 patch。沒有資料格式變更，不需要其他步驟。

不另外在測試環境演練。`infra/README.md` 對只改程式的 PR 寫的演練方式是用 Deploy Test 部署分支，但這次的風險只有兩個：映像能不能正確載入，以及正式函式有沒有這個變數。前者以實際的映像在本機確認，後者直接查正式函式；測試環境的函式有變數，證明不了正式函式也有。
