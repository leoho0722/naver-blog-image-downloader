## Context

一般任務的照片擷取在 `apps/backend/src/extraction/naver.py` 的 `download_images_from_naver_blog`：以 Playwright 開啟文章，等 `img.se-image-resource.egjs-visible` 出現後，用 `query_selector_all` 依文件順序取得圖片元素，從每個元素的 `data-lazy-src`（沒有時改用 `src`）讀出網址，把 `?type=` 換成 `w3840`，再經 `_dedup_urls` 去重、`_sort_urls_by_number` 依檔名數字排序。關閉瀏覽器之後，再依檔名數字推算應有張數與缺漏，產生 `DownloadResult` 的 `total_images` 與 `failure_downloads`。

根本原因與量測見 proposal：依檔名數字推算缺漏時建立的集合，遇到時間戳檔名會大到用完記憶體（#125）。排序與缺漏計算是 2026-03-22「逐張點開彈窗取網址」時代的產物（commit `d67ea1f`），同一天改成直接讀元素屬性（commit `c5284fa`）之後已經沒有存在的理由。

過去的決定：

- `expire-and-clean-regular-extraction` 的 Non-Goals「不改 Chromium 的啟動參數（`--single-process` 等）、擷取邏輯與等待時間，也不改圖片網址的抽取、去重與排序。」是那次 change 自己的範圍限制，沒有否決日後調整，這次接手處理排序與張數。
- `add-go-agent-photo-parser` 的「模型負責挑選正文照片（2026-12-01 重新設計）」：AI 任務的照片「依文章順序排列」，`total_images` 是選中的張數，「升級後指向同一個網址的選中照片只算一張」。這次讓一般任務在三件事上和它一致：照片依文章順序排列、指向同一個網址的照片只算一張、`total_images` 等於 `successful_downloads` 加 `failure_downloads`。兩邊對「失敗」的定義仍然不同，這次不統一：AI 任務裡沒有來源、不是核准圖片主機上的 HTTPS 網址的圖片根本不成為候選、不計入任何張數，失敗是選中的照片驗證不過（`apps/backend-go` 的 `candidateScan.addImage` 與照片驗證）；一般任務修正後，讀不到可用網址的圖片元素算失敗。
- `expire-and-clean-regular-extraction` 的「瀏覽器不寫 core dump，留下的 core 檔只在 Lambda 裡刪除」：擷取在啟動 driver 時暫時把 `RLIMIT_CORE` 的 soft limit 設成 0；它的測試 `test_start_browser_without_core_dumps` 以 `resource.setrlimit` 暫時調整上限、以 `addCleanup` 還原。這次時間戳檔名的測試沿用同一個做法調整 `RLIMIT_AS`。
- `unify-packaging-rules` 的「一般任務改用 AI 任務的檔名規則」：ZIP 檔名取自網址的檔名，備用名稱用相簿位置；這次不改打包，順序改變只影響每張照片的相簿位置。

## Goals / Non-Goals

**Goals:**

- 擷取結果的張數只依頁面上找到的圖片元素計算，不再讀檔名裡的數字；任何檔名都不會讓擷取用完記憶體。
- 圖片網址維持文章裡的順序（文件順序），重複的網址只留第一次出現的位置。
- `total_images`、`successful_downloads`、`failure_downloads` 彼此一致：`total_images` 等於另外兩者相加。

**Non-Goals:**

- 不改 Chromium 的啟動參數、開頁與等待的步驟、選取圖片元素的 selector，也不改把 `?type=` 換成 `w3840` 的規則。
- 不擋任何資源類型（#125 曾提議以 `page.route` 擋掉圖片、影片、字型，量測後確認與記憶體用完無關，不採用）；瀏覽器只准前往 Naver 主機是 #142，另外處理。
- 不改擷取 worker 發布結果的規則（何時 `completed`、何時 `failed`）、任務服務、打包服務、Go 的 AI 解析與 Web。Web 目前只把 `total_images`、`failure_downloads` 存進狀態，沒有畫面顯示，這次不新增顯示。
- 不回頭修正已經存下的任務結果：任務文件 1 天後由儲存桶的生命週期規則刪除，沒有需要搬移的資料。
- 留到以後（架構審查提出，這次不做）：
  - 三個張數改成由網址清單與失敗數推導、只算一次（例如 `DownloadResult` 加一個建立方法）。時機：Web 要顯示張數，或下次再改張數時。
  - 把 `apps/backend/src/extraction/naver.py` 的頁面擷取與擷取 worker 流程（認領、計時、寫回）拆成兩個模組。時機：做 #142，或出現第二種擷取方式時。
  - 兩種任務共同的結果規則（文章順序、重複網址只算一張、`total_images` 等於成功加失敗）集中寫到 `photo-jobs` spec。時機：Web 要顯示張數時。

## Decisions

### 張數只依圖片元素計算，不從檔名推算

`download_images_from_naver_blog` 依文件順序逐一處理 `query_selector_all` 回傳的圖片元素：

- 元素的 `data-lazy-src`（沒有時改用 `src`）有值而且以 `http` 開頭時，把 `?type=<參數>` 換成 `?type=w3840`，得到這張圖的網址；否則這個元素算失敗，`errors` 加一筆 `第{位置}張圖片無法取得 URL`（位置是元素在清單裡從 1 起算的順序，和現在的訊息相同）。
- 網址去重之後的數量是 `successful_downloads`；算失敗的元素數是 `failure_downloads`；`total_images` 是兩者相加。
- 刪除依檔名數字推算應有張數與缺漏的整段計算，也不再保留 `expected_total`、`actual_failures` 這類由檔名數字得出的值。

理由：張數只是「頁面上有幾張、拿到幾張、拿不到幾張」，元素清單已經完整回答；檔名是上傳者或手機決定的，不是序號。

替代方案：

- 保留檔名數字規則，只替最大數字加上限（例如不超過元素數的幾倍）。不採用：仍然把時間戳當序號，算出的缺漏沒有意義，只是不會用完記憶體而已。
- `total_images` 用元素總數（含重複的網址）。不採用：重複的網址只會留下一個，`total_images` 就不等於成功加失敗；AI 任務也是「指向同一個網址的照片只算一張」。

### 圖片維持文章順序，刪除依檔名數字排序

刪除 `_sort_urls_by_number`，`image_urls` 就是去重後的文件順序（`_dedup_urls` 本來就保留第一次出現的順序，維持不變）。

理由：

- `query_selector_all` 依文件順序回傳元素，一般就是讀者在文章裡看到的順序（這是 DOM 的行為，Playwright 文件沒有明寫；真實文章的驗收會核對，見 Risks）。
- 依檔名數字排序只有在「檔名數字不是遞增」時才會改變順序，而那正是排序結果和文章不同的時候；抓不到數字的圖片還會被排到最後。
- AI 任務已經依文章順序排列，兩種任務的照片順序規則一致。

替代方案：只在每個檔名都是小的連續數字（例如 `1.jpg`…`31.jpg`）時才排序。不採用：仍是猜測；文章作者的排版才是順序的依據，而當初需要排序的原因（點彈窗時順序會亂）已經不存在。

### 擷取結果測試沿用假的 Playwright，替身搬到 tests/browser_fakes.py

`apps/backend/tests/test_browser_cleanup.py` 已有一整組假的 Playwright（`PageBehavior`、`FakeElement`、`FakeFrame`、`FakePage`、`FakeBrowserContext`、`FakeBrowser`、`FakeChromium`、`FakePlaywright`、`FakeSyncPlaywright`），能直接呼叫 `download_images_from_naver_blog`。把這組類別原樣搬到新的共用模組 `apps/backend/tests/browser_fakes.py`（比照 `flow_fakes.py`，不匯入後端任何模組），`test_browser_cleanup.py` 改從那裡匯入；新的 `apps/backend/tests/test_extraction_result.py` 也從那裡匯入。

理由：測試只驗證對外行為（給定頁面上的元素，擷取結果長什麼樣子），不必為了測試而把計算拆成新的內部函式。

替代方案：

- 新測試直接從 `test_browser_cleanup` 匯入替身。不採用：測試檔之間互相依賴，日後改其中一支很容易弄壞另一支。
- 複製一份替身。不採用：兩份會漸漸不一樣。

### 時間戳檔名的測試在限制位址空間的子行程裡執行

（已由下一個決定「時間戳檔名的測試在測試行程裡暫時調低位址空間上限」取代；這一段保留原文作為紀錄，其中「子行程以非 0 結束」的描述經架構審查實測是錯的，原因見下一個決定。）

「時間戳檔名」情境的測試不在測試行程裡直接呼叫擷取，而是啟動一個子行程（同一個 Python、`PYTHONPATH` 含 `src` 與 `tests`），子行程先以 `resource.setrlimit(resource.RLIMIT_AS, ...)` 把位址空間限制在 2 GiB，再以 `browser_fakes` 的假 Playwright 呼叫 `download_images_from_naver_blog`，把結果以一行 JSON 印到標準輸出；測試檢查子行程正常結束，並比對印出的結果。

理由：舊程式遇到 `900_1795580883373.jpg` 會建立上兆個元素的集合。直接在測試行程裡跑，修正前的 RED 執行、或日後有人把這段計算加回來時，會吃光 devcontainer 或 CI 機器的記憶體，而不是單純讓測試失敗。限制位址空間後，舊程式只會在子行程裡拋出 `MemoryError`，子行程以非 0 結束，測試在幾秒內失敗。

2 GiB 是設計值：要大於子行程匯入 Playwright 與後端模組所需的位址空間，又遠小於舊程式需要的大小（165,701,910 個元素的集合就要數 GB）。實作時先在 devcontainer 量一次子行程只匯入、不擷取時的位址空間（`/proc/self/status` 的 `VmPeak`），確認離 2 GiB 有足夠空間；不夠時調高上限並在測試的註解寫明量到的數字。`RLIMIT_AS` 只在 Linux 生效，後端測試在 devcontainer 與 GitHub Actions（Ubuntu）執行，都是 Linux。

替代方案：

- 直接在測試行程裡呼叫。不採用：理由如上。
- 把張數計算拆成純函式，只測純函式。不採用：要驗證的是 `download_images_from_naver_blog` 整體的對外結果，而且純函式的測試擋不住有人在別處加回依檔名推算的計算。

### 時間戳檔名的測試在測試行程裡暫時調低位址空間上限

**Supersedes**: fix-extraction-image-count-and-order / 時間戳檔名的測試在限制位址空間的子行程裡執行

「Count photos whose file names hold timestamps」情境的測試在測試行程裡直接呼叫 `download_images_from_naver_blog`，呼叫前暫時調低位址空間上限，結束後還原：

- 只在 Linux 執行。讀 `/proc/self/status` 的 `VmSize`（測試行程當下的位址空間），把 `RLIMIT_AS` 的 soft limit 設成「`VmSize` 加 256 MiB」與原本 soft limit 兩者中較小的值，hard limit 不變；以 `addCleanup` 還原原本的 soft limit 與 hard limit。
- 不是 Linux、讀不到 `/proc/self/status` 的 `VmSize`，或 `resource.setrlimit` 拋錯時，以 `skipTest` 略過，而且不呼叫擷取：設不了上限就不執行，避免日後有人把依檔名推算的計算加回來時吃光主機記憶體。
- 決定性的檢查是比對回傳結果：`image_urls`（含順序）、`total_images`、`successful_downloads`、`failure_downloads` 與 `errors`。不能用「有沒有拋錯」或行程的結束碼判斷，因為舊程式那段計算在 `download_images_from_naver_blog` 的 `try` 裡，外層的 `except Exception` 會接住 `MemoryError`，函式照常回傳 `total_images` 0、`image_urls` 空、`errors` 只有一個空字串的結果，行程不會結束、也不會拋錯（架構審查時以修正前的映像實測：位址空間上限設為匯入後大小加 256 MiB，三個時間戳檔名得到上面的結果，行程正常結束）。

理由：

- 上限跟著當下的位址空間走：舊的計算在多用掉 256 MiB 之前就因 `MemoryError` 中止，不會吃光 devcontainer 或 CI 機器的記憶體；正確的程式處理三個圖片元素只多用極少的記憶體，離上限很遠。升級 Playwright、boto3 或 Python 後不必重新量，也沒有要寫進測試註解、tasks 或 CLAUDE.md 的量測數字。256 MiB 是設計值，實作時在 devcontainer 以修正前的程式確認這個測試會失敗（結果不符）且在幾秒內結束。
- 不開子行程，就不必處理子行程程式放哪裡、`PYTHONPATH`（CI 是 `PYTHONPATH=src` 搭配 `discover -s tests`，任務的驗證指令是 `PYTHONPATH=src:tests`）與 `TMPDIR` 的傳遞。
- `download_images_from_naver_blog` 本身不開執行緒、不調整 `RLIMIT_AS`（它只在啟動 driver 時暫時把 `RLIMIT_CORE` 設成 0），unittest 也是一個接一個執行測試，暫時調低的上限只影響這一次呼叫。
- 非 Linux 略過這個測試後，「依檔名數字推算」的回歸仍由另外三個情境的測試抓到（依修正前的程式推演）：「Keep the article order of the photos」會被重排成 `1.jpg`、`2.jpg`、`3.jpg`、`photo.jpg`；「Count an image element without a usable URL as a failure」的 `failure_downloads` 會是 4 而不是 2；「Count a repeated photo URL once」的 `total_images` 會是 2 而不是 1。

替代方案：

- 子行程加固定 2 GiB 上限（被取代的決定）。不採用：要處理子行程程式的位置、`PYTHONPATH` 在 CI 與任務指令的差異與 `TMPDIR` 的傳遞；2 GiB 要人工量 `VmPeak` 確認並記在三個地方，而且太寬，舊計算要真的用掉約 2 GiB 才失敗。
- 直接在測試行程裡呼叫、不設上限。不採用：舊計算被加回來時會吃光機器的記憶體，而不是單純讓測試失敗。
- 把張數計算拆成純函式，只測純函式。不採用：要驗證的是 `download_images_from_naver_blog` 整體的對外結果，而且純函式的測試擋不住有人在別處加回依檔名推算的計算。

## Implementation Contract

**行為**（呼叫 `download_images_from_naver_blog(blog_url)`，頁面上找到 N 個圖片元素時）：

- 讀得到可用網址的元素有 U 個不同的網址、讀不到的元素有 F 個時：`image_urls` 是這 U 個網址（已換成 `?type=w3840`），依它們第一次出現的文件順序排列；`successful_downloads = U`、`failure_downloads = F`、`total_images = U + F`；`errors` 依元素順序，每個讀不到網址的元素一筆 `第{位置}張圖片無法取得 URL`。
- 檔名裡有沒有數字、數字多大，都不影響回傳的網址、順序與張數；執行時間與記憶體只和元素數有關。
- 沒有找到任何圖片元素、等待圖片元素逾時或拋錯時，回傳值和現在相同（例如 `0, 0, 0, [], ["未找到任何圖片"]`）。

**介面**：

- `download_images_from_naver_blog(blog_url: str) -> DownloadResult` 的參數與回傳型別不變；`DownloadResult` 的欄位不變，`apps/backend/src/data_models.py` 裡三個張數欄位的說明改成上面的定義。
- 刪除 `_sort_urls_by_number`；`_dedup_urls` 保留。
- 新的測試替身模組 `apps/backend/tests/browser_fakes.py`，提供上述九個類別，不匯入後端任何模組。

**失敗情況**：沒有新的錯誤種類。讀不到網址的元素只影響它自己（計入失敗、留一筆訊息），其他圖片照常回傳；擷取 worker 依現有規則決定任務 `completed` 或 `failed`。

**驗收**：

- `apps/backend/tests/test_extraction_result.py` 涵蓋 spec 新需求的四個情境（時間戳檔名、文章順序、讀不到網址、重複網址），每個測試都比對回傳結果（`image_urls` 含順序、三個張數與 `errors`），不以有沒有拋錯判斷；時間戳檔名的測試依決定「時間戳檔名的測試在測試行程裡暫時調低位址空間上限」執行，非 Linux 略過。在 devcontainer（Linux）以修正前的程式執行時四個測試都因結果不符而失敗、在幾秒內結束、沒有吃光記憶體；修正後在 devcontainer 執行後端全部 unittest 與 ruff 都通過；`test_browser_cleanup.py` 改匯入之後原本的測試都照常通過。
- 本機以後端映像建 2 GB 容器，直接呼叫 `download_images_from_naver_blog('https://blog.naver.com/14bogang/224508317507')` 正常回傳 12 個網址（修正前實測被記憶體上限中止），而且網址的順序和文章裡的照片順序一致。
- 真實文章的驗收除了張數，也核對回傳的照片順序和文章一致（對照頁面開頭與結尾幾張，或對照同一篇文章的 AI 任務結果）；順序不一致時在合併前停下來決定。
- 測試環境與正式環境的確認見 tasks。

**範圍**：

- 在範圍內：`naver.py` 的張數與順序，以及說明這兩件事的模組說明、函式說明與註解；`data_models.py` 的欄位說明；測試替身搬移與新測試，`test_browser_cleanup.py` 裡描述照片依檔名編號排序的註解；說明文件（`apps/backend/CLAUDE.md` 的 `naver.py` 模組說明、一般擷取流程、測試清單，以及「根本解法在 #125」那句；`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md` 的目錄註解與 `result` 欄位表，表格只寫兩種任務共同的三條規則，失敗的定義分開說明）；後端版號 `3.0.6` → `3.0.7`（patch，修正）。
- 不在範圍內：見 Non-Goals。

## Risks / Trade-offs

- [有些文章的檔名數字原本不是遞增，修正後照片順序會改變] → 改變後的順序就是文章裡的順序，與 AI 任務一致；檔名數字遞增或抓不到數字的文章，順序和現在相同（舊的排序在這兩種情況不會重排）。
- [`failure_downloads` 與 `total_images` 的值和以前不同] → Web 只存不顯示，任務服務與打包服務不讀這兩個欄位；張數改成彼此一致的定義。
- [搬移測試替身時漏搬或改到行為，讓 `test_browser_cleanup.py` 的結果失真] → 類別原樣搬移、不改內容，搬完先單獨跑 `test_browser_cleanup.py` 確認全部通過，再寫新測試。
- [「瀏覽器回傳的順序就是文章順序」單元測試驗不到：假的 `query_selector_all` 只照設定的順序回傳，而 Playwright 文件沒有保證 `query_selector_all` 的回傳順序（這個方法也被標為不建議使用），靠的是 DOM 的行為。幻燈片或拼貼版面的圖片群組，DOM 順序可能和讀者看到的順序不同，或有複製出來的節點（推測，目前沒有樣本）] → 真實文章的驗收（本機容器、測試環境、正式環境）都核對回傳順序和文章一致；不一致時在合併前停下來決定。要確認這個推測，需要一篇含幻燈片或拼貼版面的文章。
- [時間戳檔名的測試暫時調低了整個測試行程的位址空間上限] → 只在這一次呼叫期間生效，以 `addCleanup` 還原；擷取函式本身不開執行緒，unittest 一次只執行一個測試。隔離比子行程弱，換來不必處理子行程的環境設定。
- [漏抓的照片不再被計為失敗：擷取只處理 `img.se-image-resource.egjs-visible` 選到的元素，沒被選到的照片不會出現在任何張數裡。舊程式在檔名剛好是 `1.jpg`…`N.jpg` 時，能從編號的缺口算出漏抓的張數；修正後這個訊號消失（PR #199 的 code review 提出）] → selector 不在這次範圍（見 Non-Goals）；舊的缺口算法只對這種檔名有效，其他檔名算出的缺漏沒有意義。本機容器驗收時，`14bogang/224508317507` 捲到底後的 `img.se-image-resource` 有 12 個，擷取也回傳 12 張，沒有漏抓。要知道漏抓有多常見，需要比對多篇文章捲到底之後的 `img.se-image-resource` 數量與擷取的張數。
- [失敗依元素計算、不去重：同一張照片若同時出現在一個讀得到網址的元素與一個讀不到網址的元素（例如幻燈片複製出來的節點），`total_images` 會把它算成一次成功加一次失敗（PR #199 的 code review 提出，推測，目前沒有樣本）] → 讀不到網址的元素沒有網址可以比對是不是同一張照片，無法去重；測試環境與正式環境的驗收若出現 `failure_downloads` 大於 0，再看是不是這種情況。
- [部署後發現問題要退回] → 照一般流程部署上一版（`backend-v3.0.6`）即可：沒有資料或儲存格式的遷移，任務文件的欄位與格式不變。
