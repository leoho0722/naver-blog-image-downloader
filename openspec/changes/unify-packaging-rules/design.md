## Context

GitHub issue #64。打包在 #61 之後集中在 `apps/backend/src/packager/`，但兩種任務仍走兩套規則：

- **檔名**：AI 任務經 `packager.filenames.unique_ai_zip_filenames` 產生安全、不重複的檔名；一般任務經 `regular_zip_filename` 直接用解碼後的網址最後一段。同名照片或重複的 `indices` 會寫到同一個暫存檔，`..%2F` 解碼後會跳出暫存資料夾，ZIP 裡也會出現 `../` 開頭的項目（#64 的留言已在 `main` 上確認）。
- **下載**：`packager.fetcher.download_images` 只有在拿到 AI 主機清單時才逐跳檢查轉址（`follow_redirects=allowed_ai_hosts is None`），一般任務不限主機、自動跟隨轉址。後端又沒有檢查一般任務的 `blog_url` 網域（#93），所以 `image_urls` 不一定來自 Naver。
- **狀態**：`jobs.service.get_packageable` 只對 `parser: "ai"` 的任務要求已完成；一般任務照收，等 worker 發現沒有結果時才失敗。

主機清單目前由環境變數 `AI_IMAGE_HOSTS` 提供，Python 與 Go 各自讀取：
- 兩份模板（`infra/photo-resources.yaml`、`infra/ai-parser.yaml`）都以字面值寫成 `postfiles.pstatic.net,mblogthumb-phinf.pstatic.net`。
- `apps/backend-go/infra_contract_test.go` 檢查兩份模板的值等於 Go 的核准清單 `approvedImageHosts`。
- `infra/contract/shared` 與 `infra/contract/aiparser` 檢查變數名稱與字面值。

先前的決策沿用如下：
- `02-launch-ai-parser-in-production` /「拿掉 AI 路由的開關」：Python 在兩個環境一律取得圖片主機清單，而且是寫在模板裡的字面值。改名後的 `IMAGE_HOSTS` 照舊遵守，不加開關。
- `01-cover-python-backend-flows` /「Spec 補上一般擷取並改寫打包的 requirement」：當時就寫明 #64 改成要求已完成時，要修改「Regular jobs are packaged without a status check」。這次照做。
- `02-split-python-backend-by-responsibility` /「派送、下載與只供測試的參數」：`download_images` 保留主機清單與 `client_factory` 兩個關鍵字參數，供純函式測試使用。這次只把 `ai_image_hosts` 改名為 `image_hosts`，參數仍保留。

部署的限制：Deploy Test 的映像取自輸入的 commit，模板與參數檔一律取自 `main`（`infra/README.md`「映像取自輸入的 commit，模板與參數檔一律取自 `main`」）。

## Goals / Non-Goals

**Goals:**

- 一般任務與 AI 任務用同一套 ZIP 內檔名規則、同一套主機與轉址檢查。
- 打包前一律要求任務已完成，一般任務沒完成也回 409。
- 被擋下的網址或轉址目的地，在 CloudWatch 留下可以用 Logs Insights 篩選的 JSON 紀錄。
- 圖片主機清單的環境變數在 Python 與 Go 都改名為 `IMAGE_HOSTS`，而且每個 PR 合併前都能在測試環境演練。

**Non-Goals:**

- 不去除重複的 `indices`：`[1, 1]` 會產生兩個名稱不同、內容相同的項目，與 AI 任務現在的行為一致。
- 不檢查 `blog_url` 的網域（#93）。不改 ZIP 的寫法（#71），不改打包 log 的位置（#72），不拆出打包服務（#65）。
- 核准的主機清單只加入 `blogfiles.pstatic.net`（見決策「核准清單加入 blogfiles.pstatic.net」），不加入其他主機。部落客嵌入的外部網站圖片（例如 `www.revu.net`）不加入，依設計擋下（見決策「部落客嵌入的外部網站圖片依設計擋下」）。若「啟用前先調查真實文章的圖片主機」補跑時又發現清單外的 Naver 圖片主機，先暫停，以 `/spectra-ingest` 決定。
- 不在擷取時把 `blogfiles.pstatic.net` 改寫成其他主機，擷取程式不變。
- 不改打包快取鍵，也不主動讓舊的快取失效（見決策「舊快取的 ZIP 不重建」）。
- 不改 AI 任務的拒絕訊息，不改 Web，不改 API 路由與 S3 存放位置。
- 不把 `test_ai_image_download.py`、`test_ai_packaging.py` 改名：檔名不影響行為，改名只會讓這次的 diff 變大。

## Decisions

### 一般任務改用 AI 任務的檔名規則

`packager/filenames.py` 只留一套規則：
- `unique_ai_zip_filenames` 改名為 `unique_zip_filenames`，`AI_MAX_FILENAME_BYTES` 改名為 `MAX_FILENAME_BYTES`。
- 刪除 `regular_zip_filename`。
- `fetcher.download_images` 對所有任務呼叫 `unique_zip_filenames(image_urls, album_positions)`，備用名稱一律用相簿位置。

規則本身一字不改：保留 Unicode 字母與數字，大小寫不分地避開重名與 `images.zip`，最多 255 個 UTF-8 位元組。

- 理由：AI 那一套已經擋下分隔字元、`..` 與控制字元，處理了重名與長度。沿用它，兩種任務的檔名就只有一個出處，#65 拆打包服務時也只搬一套。
- 替代方案：替一般任務另寫一套比較寬鬆的規則，保留 `2.png` 這類依選取順序的名稱。不採用：兩套規則正是問題的來源；依選取順序編號時，同一張照片在不同選取範圍裡會有不同的名稱。

### 所有任務都檢查圖片主機與逐跳轉址

`packager/fetcher.py` 不再分 AI 與一般任務：
- `get_ai_image_hosts` 改名為 `get_image_hosts`，改讀 `IMAGE_HOSTS`。
- `_AI_ALLOWED_IMAGE_HOSTS` 改名為 `_ALLOWED_IMAGE_HOSTS`，加入 `blogfiles.pstatic.net`，成為三個主機（見決策「核准清單加入 blogfiles.pstatic.net」）。
- `_validate_ai_image_url` 改名為 `_validate_image_url`，`_request_ai_image` 改名為 `_request_image`，`AI_IMAGE_MAX_REDIRECTS` 改名為 `IMAGE_MAX_REDIRECTS`（仍是 4）。
- `download_images` 一律以 `follow_redirects=False` 建立用戶端，每張照片都經 `_request_image` 逐跳檢查。
- `image_hosts` 參數為 None 時改成讀取環境變數，不再代表「不檢查」。

錯誤訊息拿掉「AI」字樣，例如「AI 圖片網址格式錯誤。」改成「圖片網址格式錯誤。」，「AI_IMAGE_HOSTS 設定格式錯誤。」改成「IMAGE_HOSTS 設定格式錯誤。」。

- 理由：一般任務的網址來自頁面上的 `img` 屬性，後端又沒檢查 `blog_url`。把主機限制放在下載這一端，不管網址從哪裡來都有效。
- 替代方案：只對一般任務檢查第一個網址，轉址照舊自動跟隨。不採用：自動跟隨轉址就能把請求帶到清單外的主機，等於沒有限制。

### 被擋的主機以 JSON 紀錄

`helper.py` 新增 `log_event(entry: dict)`：
- 一律以 `print(json.dumps(entry, ensure_ascii=False))` 印出一行 JSON，不加 `[DEBUG]` 前綴、不受 `DEBUG_MODE` 影響。
- 同時把 `{"timestamp": ..., **entry}` 收進 log list，打包結束時跟著寫進打包 log。

`fetcher` 新增具名例外 `BlockedImageHostError(ValueError)`，帶 `stage`（`url` 或 `redirect`）、`scheme`、`host`（小寫，沒有主機時是空字串）：
- 網址解析得出來，但任何一項檢查不通過時拋出：scheme 不是 https、沒有主機或主機不在清單、帶帳密、帶連接埠、主機結尾有句點、netloc 與主機不一致。
- 網址本身不是字串、是空字串、前後有空白或含控制字元、無法解析時，照舊拋出一般的 `ValueError`。這些只算下載失敗，不寫這筆紀錄。

`download_images` 新增關鍵字參數 `log_fields`。某張照片因 `BlockedImageHostError` 失敗時，以 `log_event` 寫出 `{"event": "image_host_blocked", **log_fields, "stage", "scheme", "host"}`。打包 worker 傳入的 `log_fields` 是 `package_id`、`job_id`，以及 `parser`（任務文件的 `parser` 是 `"ai"` 時為 `ai`，其他為 `regular`）。紀錄不含網址的路徑、查詢字串與帳密。

- 理由：
  - 正式環境的 `DEBUG_MODE` 雖然開著，`debug_print` 印出的是純文字，`log_entry` 印出的是 Python dict 的寫法，Logs Insights 都無法以欄位篩選。
  - Go 已用 `event` 欄位區分紀錄種類（`apps/backend-go/observability.go`），Python 沿用同一個欄位名稱。
  - 打包 log 存在 `jobs/` 底下，1 天後到期。CloudWatch 的紀錄在正式環境保留 7 天、測試環境保留 14 天（`infra/photo-resources.yaml` 的 `LogRetentionInDays`），夠用來事後查詢。
- 替代方案：沿用 `helper.log_entry`。不採用：它只在 `DEBUG_MODE` 開啟時印出，測試環境沒有開；而且印出的不是 JSON。

### 打包前要求任務已完成，拒絕訊息依任務種類決定

`jobs.service.get_packageable` 對所有任務檢查已保存的狀態：
- 一般任務沒有到期欄位，不做逾時收斂，只要狀態不是 `completed` 就拋出 `JobNotReadyError`。
- AI 任務的流程不變。

`JobNotReadyError` 新增屬性 `is_ai`（任務文件的 `parser` 是否為 `"ai"`）。`packager.service.rejection_message(status, *, is_ai)` 依任務種類與狀態回傳四種訊息：
- AI 任務沿用原本兩句。
- 一般任務是「照片擷取尚未完成，請稍後再試。」與「照片擷取已失敗，無法打包，請重新提交文章。」。

`routes/photos.py` 與 `packager/worker.py` 都把 `error.is_ai` 傳給它。

- 理由：「AI 解析」這幾個字對一般任務不正確。任務規則照舊以具名例外回報，訊息由打包那一邊決定，HTTP 對應留在入口（沿用 `02-split-python-backend-by-responsibility` /「任務規則以具名例外回報，HTTP 對應留在入口」）。
- 替代方案：兩種任務共用一組不提「AI」的訊息。不採用：會改掉 AI 任務現有的訊息，超出 #64 的範圍。

### 環境變數改名分兩個 PR

2026-12-10 使用者決定：Python 與 Go 都改名為 `IMAGE_HOSTS`，分兩個 PR。

- **PR 1（擴充）**：
  - 兩份模板在 `AI_IMAGE_HOSTS` 旁加上 `IMAGE_HOSTS`。`IMAGE_HOSTS` 的字面值是擴充後的三個主機，`AI_IMAGE_HOSTS` 維持原本兩個主機。
  - Go 的核准清單 `approvedImageHosts` 加入 `blogfiles.pstatic.net`。
  - 一致性測試要求兩個名稱都在、都是字面值；`IMAGE_HOSTS` 等於 Go 的核准清單，`AI_IMAGE_HOSTS` 等於原本的兩個主機。
  - 後端升為 patch 2.0.6，Go 升為 patch 1.0.4。程式仍讀 `AI_IMAGE_HOSTS`，實際使用的清單不變，行為不變。
  - 2026-12-10 修改：原本 PR 1 的兩個名稱字面值相同、Go 程式不變。改成上面的寫法，取代原本的做法（見決策「核准清單加入 blogfiles.pstatic.net」）。
- **PR 2（切換並移除）**：Python 與 Go 的程式改讀 `IMAGE_HOSTS`，兩份模板移除 `AI_IMAGE_HOSTS`，一致性測試只認 `IMAGE_HOSTS`。同時完成打包規則的統一，Python 的核准集合加入 `blogfiles.pstatic.net`。後端升為 minor 2.1.0，Go 升為 patch 1.0.5。

- 理由：
  - Deploy Test 的模板取自 `main`。PR 2 演練時，`main` 已有 PR 1 加上的新名稱（三個主機），新程式讀得到，所以 `blogfiles.pstatic.net` 的照片也能在演練中驗證。
  - PR 2 合併後，CD 以同一次 stack 更新同時換上新映像與只剩新名稱的模板。
  - 回復 PR 2 時，模板回到 PR 1 的狀態（兩個名稱都在），舊程式照常讀到 `AI_IMAGE_HOSTS`。
- 替代方案：
  - 一個 PR、程式兩個名稱都讀：之後還要再開一個 PR 移除相容寫法。
  - 只改 Python：Go 的清單只用在 AI 解析，名稱本身沒錯，但兩邊同一份清單會叫不同的名稱。
  - 不改名。
  - 三者都由使用者選擇不採用。

### 啟用前先調查真實文章的圖片主機

PR 1 之前，在測試環境以目前的程式執行一般擷取：
- 文章是 12 篇以上擷取完成的公開文章，來自 12 個以上不同的部落格。2026-12-10 經擁有者同意，改由實作者從 Naver 部落格搜尋挑選、擁有者確認清單。
- 記錄每個 `image_urls` 的 scheme 與主機。
- 從本機對每個網址發出不跟隨轉址的 GET，記錄狀態碼與 `Location` 的主機，逐跳追到不再轉址為止，最多 5 跳。

通過條件：
- 所有網址與轉址目的地都是 HTTPS。
- Naver 的圖片主機都在 `postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net`、`blogfiles.pstatic.net` 之內（2026-12-10 起，見決策「核准清單加入 blogfiles.pstatic.net」）。Naver 的圖片主機指網域結尾是 `pstatic.net`、`naver.net` 或 `naver.com` 的主機。
- 其他網域的圖片是部落客嵌入的外部網站圖片，依設計擋下，不算不通過，只在結果表列出主機與張數（2026-12-10 起，見決策「部落客嵌入的外部網站圖片依設計擋下」）。
- 沒有照片需要 4 次以上的轉址。

任何一項不符，就暫停並以 `/spectra-ingest` 決定是否擴充清單。擴充清單會同時影響 Go 的 `approvedImageHosts` 與一致性測試。

調查經過（2026-12-10 實測）：
- 第一輪發現 `blogfiles.pstatic.net`，由決策「核准清單加入 blogfiles.pstatic.net」處理；擷取完成的只有 11 篇。
- 補跑 5 篇（來自 5 個新部落格），3 篇擷取完成，另 2 篇超過 4 分鐘仍是 `processing`。合計擷取完成 14 篇、來自 14 個部落格，共 379 張照片。
- 補跑發現 `www.revu.net` 的 1 張圖，由決策「部落客嵌入的外部網站圖片依設計擋下」處理。

- 理由：目前看過的一般任務只出現 `postfiles.pstatic.net`（PR #92 的測試與正式演練），但兩次演練用的是同一篇文章（23 張照片），不足以斷定。主機清單太窄時，使用者會看到照片下載失敗。
- 替代方案：直接啟用，靠被擋主機的紀錄事後補清單。不採用：上線後漏掉的照片已經影響到使用者。

### 核准清單加入 blogfiles.pstatic.net

2026-12-10 使用者決定：核准的圖片主機從兩個擴充為三個，加入 `blogfiles.pstatic.net`。取代 Non-Goals 原本的「不擴充核准的主機清單，仍只有 `postfiles.pstatic.net` 與 `mblogthumb-phinf.pstatic.net`」，以及決策「啟用前先調查真實文章的圖片主機」原本只認兩個主機的通過條件。

調查結果（2026-12-10 實測，測試環境、當時部署的程式）：
- 送出 14 篇文章、來自 14 個部落格；11 篇擷取完成，共 302 張照片。
- 302 個網址都是 HTTPS，都不轉址，直接回 200。
- 主機：`postfiles.pstatic.net` 299 張，`blogfiles.pstatic.net` 3 張。
- `blogfiles.pstatic.net` 的 3 張都在同一篇文章（`danharutravel/224192039897`，14 張裡的第 1、5、10 張）。它們是 GIF 與 PNG，頁面上只有 `src`、沒有 `data-lazy-src`。
- 同一個路徑改從 `postfiles.pstatic.net` 下載，3 張的位元組都相同（SHA-256 一致）。

清單放在哪裡：
- Go：`apps/backend-go/parser.go` 的 `approvedImageHosts`，PR 1 加入。環境設定只能從這份清單挑選（`validatePhotoParserSettings`）；解析器實際使用的是環境設定解析出的清單（`parserSettings.imageHosts`，用在候選照片的篩選與只能連到這些主機的 HTTP 用戶端）。PR 1 的 `AI_IMAGE_HOSTS` 仍是兩個主機，所以 AI 解析的行為不變；PR 2 改讀三個主機的 `IMAGE_HOSTS` 後，AI 任務才開始接受這個主機的照片。
- Python：`packager/fetcher.py` 的 `_ALLOWED_IMAGE_HOSTS`，PR 2 加入。PR 1 的 Python 仍讀兩個主機的 `AI_IMAGE_HOSTS`，不需要改。
- 模板：`IMAGE_HOSTS` 寫成 `postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net`。

- 理由：
  - 它是 Naver 自己的圖片主機，與另外兩個同屬 `pstatic.net`，調查中只走 HTTPS、不轉址。
  - 不加入的話，這類照片在一般任務打包時會下載失敗，在 AI 解析時也不會成為候選照片。
  - Go 的核准清單放在 PR 1，是為了讓 PR 1 的一致性測試能要求 `IMAGE_HOSTS` 等於 Go 的核准清單，而且 PR 2 演練時 `main` 的模板已經是三個主機。
- 替代方案：
  - 擷取時把 `blogfiles.pstatic.net` 改寫成 `postfiles.pstatic.net`，核准清單不變。不採用：要改一般擷取，超出 #64 的範圍；兩個主機內容相同只是這次實測的結果，不是 Naver 公開保證的行為。
  - 維持兩個主機，接受這類照片下載失敗。使用者不採用。
- 版號：PR 2 之後 AI 任務會多出原本被略過的照片，屬於照片遺漏的修正，Go 仍升 patch 1.0.5。

### 部落客嵌入的外部網站圖片依設計擋下

2026-12-10 使用者決定：不把 `www.revu.net` 加進核准清單。部落客嵌入文章的外部網站圖片，在所有任務都依設計擋下，算下載失敗、寫出 `image_host_blocked` 紀錄，其他照片照常打包。這修改了決策「啟用前先調查真實文章的圖片主機」的通過條件：原本是所有主機都要在核准清單內，改成只要求 Naver 的圖片主機在清單內。

調查結果（2026-12-10 實測）：
- 文章 `basketchild/224446782792` 的 26 張圖中，第 1 張是 `https://www.revu.net/campaign/img.php?p=<雜湊>&v=5`。它在頁面上是一般的 `se-image-resource` 圖片，回應是 `image/png`。
- REVU 是韓國的部落客業配平台，這張是業配活動的聲明圖，由對方網站的 PHP 程式動態產生。
- 14 篇擷取完成的文章中，只有這 1 篇有外部網站圖片。

使用者會看到的變化：
- 一般任務的 ZIP 不再包含這類圖片。原本的一般任務會照樣下載它。
- AI 任務原本就只收核准主機的照片，不受影響。

- 理由：
  - 它是第三方網站的動態網址，不是 Naver 的圖片主機，也不是文章本身的照片。
  - 把它加進清單，等於讓後端可以向業配平台發出請求，違反「只連 Naver 圖片主機」的目標。
- 替代方案：
  - 把 `www.revu.net` 加進核准清單。使用者不採用，理由同上。
  - 一般任務不限制第一個網址的主機。不採用：理由見決策「所有任務都檢查圖片主機與逐跳轉址」。

### 舊快取的 ZIP 不重建

快取鍵仍是 `job_id` 加排序後的 `indices`。部署前已完成的一般任務打包，在同一個任務、同一組選取範圍下，仍會回傳舊檔名規則的 ZIP。

- 理由：
  - 打包請求先確認任務存在才查快取，任務文件放在 `jobs/` 底下，1 天後到期，所以舊 ZIP 最多再被取用約 1 天。
  - 為此在快取鍵加上規則版本，會改到「Package cache reuses existing ZIP for same job and indices」的快取鍵定義。
- 替代方案：快取鍵加上規則版本。不採用，理由同上。

## Implementation Contract

**行為（部署 PR 2 之後）：**

- 一般任務的 `package` 請求：
  - 任務不是 `completed` 時回 409，訊息為「照片擷取尚未完成，請稍後再試。」（`failed` 時為「照片擷取已失敗，無法打包，請重新提交文章。」）。
  - 這時不查快取、不建立打包文件、不派送 worker。
  - AI 任務的 409 訊息不變。
- 打包 worker 對所有任務：
  - 只向核准主機（三個）的 HTTPS 網址發出請求，逐跳檢查轉址，最多 4 次。
  - ZIP 內檔名依 `unique_zip_filenames`，備用名稱為 `photo_<相簿位置>.jpg`。
  - 被擋的照片算下載失敗，部分失敗仍照常完成。
- 每個被擋的網址或轉址目的地，在函式的標準輸出印出一行 JSON：

  ```json
  {"event": "image_host_blocked", "package_id": "<id>", "job_id": "<id>", "parser": "regular", "stage": "url", "scheme": "https", "host": "images.example"}
  ```

  同一筆內容也出現在該次打包的 log 裡（多一個 `timestamp`）。
- Python 讀 `IMAGE_HOSTS`，缺少或不合法時：
  - 打包變成 `failed`，`error` 是 `get_image_hosts` 拋出的訊息，例如「IMAGE_HOSTS 未設定或沒有有效的圖片主機。」。
  - 不發出任何下載請求。
- Go 讀 `IMAGE_HOSTS`，設定錯誤的訊息把 `AI_IMAGE_HOSTS` 換成 `IMAGE_HOSTS`，錯誤分類（`setupCategoryInvalidImageHosts`）不變。

**介面：**

- `jobs.service.JobNotReadyError(status, is_ai)`：
  - `status` 是已保存的狀態，讀不到時為 None。
  - `is_ai` 為 bool。
- `packager.service.rejection_message(status, *, is_ai) -> str`
- `packager.filenames.unique_zip_filenames(image_urls, album_positions=None) -> list[str]`、`MAX_FILENAME_BYTES = 255`
- `packager.fetcher` 的公開介面：
  - `get_image_hosts(config_value=None) -> frozenset[str]`：只接受 `postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net`、`blogfiles.pstatic.net` 三個主機
  - `IMAGE_MAX_REDIRECTS = 4`
  - `BlockedImageHostError`，屬性為 `stage`、`scheme`、`host`
  - `download_images(image_urls, tmp_dir, image_hosts=None, client_factory=None, album_positions=None, log_fields=None) -> list[tuple[str, str]]`
- `helper.log_event(entry: dict) -> None`
- Go：PR 1 之後，`approvedImageHosts` 是 `postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net`、`blogfiles.pstatic.net` 三個主機。
- 模板：
  - PR 1 之後：兩個函式都有 `AI_IMAGE_HOSTS`（`postfiles.pstatic.net,mblogthumb-phinf.pstatic.net`）與 `IMAGE_HOSTS`（`postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net`）。
  - PR 2 之後：只有 `IMAGE_HOSTS`，值同上。

**驗收：**

- Python 測試（`apps/backend`，在 devcontainer 以 `PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests` 執行）：
  - 涵蓋 delta spec 的每個情境與範例表的每一列，並以 `# spectra-scenario:` 標註。
  - 架構看守測試照常通過。
- `uv run --no-sync ruff check .` 與 `uv run --no-sync ruff format --check .` 通過。
- 在 `apps/backend-go` 與 `infra/contract` 執行 `go test ./...` 通過。
- PR 2 完成後，以 `git grep -n "AI_IMAGE_HOSTS\|regular_zip_filename\|get_ai_image_hosts\|unique_ai_zip_filenames" -- . ':!openspec'` 確認沒有結果。
- 測試環境演練與正式環境確認的項目見 tasks.md。

**範圍：**

- 包含：
  - `apps/backend/src` 的 `packager`、`jobs/service.py`、`routes/photos.py`、`helper.py`
  - `apps/backend-go` 讀取環境變數的地方與它的測試
  - 兩份模板與三處一致性測試
  - 相關文件與版號
- 不包含：
  - Web
  - API Gateway 模板
  - 共用任務案例 `contracts/job/cases.json`（裡面的 `blogfiles.pstatic.net` 網址只用在狀態查詢的測試，不經過下載）
  - 平台版號

## Risks / Trade-offs

- [真實文章出現清單外的主機，一般任務的照片因此下載失敗] → 由決策「啟用前先調查真實文章的圖片主機」先擋。上線後再以 `image_host_blocked` 的紀錄持續觀察，例如在 Logs Insights 篩選 `event = "image_host_blocked"`。
- [Go 改讀 `IMAGE_HOSTS` 時模板只有舊名稱，Go 無法建立解析器，AI 解析全部失敗] → PR 1 先讓模板提供新名稱並部署。PR 2 的測試環境演練與正式環境確認，都實際跑一次 AI 解析。
- [PR 1 與 PR 2 之間有人改了模板裡的主機清單，兩個名稱的值不一致] → PR 1 的一致性測試要求兩個名稱的值都等於 Go 的核准清單。
- [舊快取回傳舊檔名的 ZIP] → 最多約 1 天（見決策「舊快取的 ZIP 不重建」）。
- [業配文章開頭的聲明圖等外部網站圖片不再出現在一般任務的 ZIP] → 依設計擋下（見決策「部落客嵌入的外部網站圖片依設計擋下」）；實測 14 篇中有 1 篇出現。上線後以 `image_host_blocked` 紀錄觀察被擋的外部主機與次數。
- [核准清單多一個主機，後端可以連到的範圍變大] → 只加入 Naver 自己的 `blogfiles.pstatic.net`，仍只走 HTTPS、逐跳檢查轉址；清單仍寫死在 Go 與 Python 的程式裡，環境設定無法新增主機。
- [一般任務卡在 `processing`] → 2026-12-10 調查時有 2 篇超過 10 分鐘仍是 `processing`（函式逾時是 120 秒，推測被中止後沒有寫回失敗，測試環境的 `naver-test-deployer` 沒有日誌讀取權限，未確認），另 1 篇因「等待圖片元素超時」失敗。這是擷取本身的既有問題，不在這次範圍：新規則下這類任務打包會一直回 409，舊規則則是回 202 之後打包失敗，兩者都拿不到照片。另開 issue 追蹤。
- [PR 2 合併後，Backend Go CD 比 Backend CD 先完成部署] → 這段期間 Go 已讀三個主機的 `IMAGE_HOSTS`，AI 解析可能選出 `blogfiles.pstatic.net` 的照片，舊版 Python 仍以兩個主機的 `AI_IMAGE_HOSTS` 檢查，這些照片會從 AI 任務的 ZIP 漏掉，直到 Backend CD 完成。兩條 CD 各自只部署自己的模板與程式，不會讀不到設定；影響只限這段期間內含 `blogfiles.pstatic.net` 照片的 AI 任務（調查中 379 張有 3 張），接受，不另外控制部署順序。
- [一般任務還沒完成就要求打包，從 202 變成 409] → Web 只在任務完成後才提供打包，409 時照常顯示後端訊息。舊版 Flutter App 不需相容。

## Migration Plan

1. 測試環境調查圖片主機（不需要部署）。
2. PR 1 合併：
   - Backend CD 部署 2.0.6，Backend Go CD 部署 1.0.4，兩邊的模板都有新舊兩個名稱（新名稱三個主機、舊名稱兩個主機）。Go 的核准清單多了 `blogfiles.pstatic.net`，但程式仍讀舊名稱，行為不變。
   - 正式環境不需要另外確認，看 CD 成功與 tag 即可。
3. PR 2 演練：以 Deploy Test 部署 PR 2 的分支（模板取自已含 PR 1 的 `main`），跑一般任務（含 `blogfiles.pstatic.net` 照片的文章）、AI 任務與被擋主機的情境。
4. PR 2 合併：
   - Backend CD 部署 2.1.0，Backend Go CD 部署 1.0.5，模板只剩 `IMAGE_HOSTS`。
   - 以正式 API 確認一般任務的打包與 AI 解析。
5. 回復：
   - PR 2 出問題時，以 revert PR 回到 PR 1 的程式與模板（兩個名稱都在），並 bump 版號讓 CD 部署。
   - PR 1 本身不改程式行為，不需要回復程序。
